// Command optreport joins final IR decisions, a linked image and optional
// external execution counts. Nothing in this command influences compilation.
package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

type summary struct {
	IROps *optimization.IROperationTotals `json:"ir_operations,omitempty"`

	Manifest   *optimization.Manifest    `json:"optimization_manifest,omitempty"`
	HasLink    bool                      `json:"has_link"`
	Enabled    []string                  `json:"enabled,omitempty"`
	Counts     map[string]int            `json:"site_counts,omitempty"`
	Version    int                       `json:"version"`
	Source     string                    `json:"semantic_sha256,omitempty"`
	Sites      map[string][]uint32       `json:"sites,omitempty"`
	Outcomes   map[string]map[string]int `json:"outcomes,omitempty"`
	Stores     map[string]map[string]int `json:"stores,omitempty"`
	Unlinked   []string                  `json:"unlinked,omitempty"`
	Helpers    []*symbol                 `json:"linked"`
	Window     *window                   `json:"window,omitempty"`
	Overall    counters                  `json:"overall"`
	Families   map[string]*cost          `json:"families"`
	Difference *delta                    `json:"change,omitempty"`
}

type symbol struct {
	PC     uint32 `json:"pc"`
	Size   uint32 `json:"size"`
	Name   string `json:"symbol"`
	Family string `json:"family"`
	// A joined helper can implement more than one pass per successful entry.
	Parts          []string `json:"parts,omitempty"`
	GuardsSaved    int      `json:"guards_saved_per_hit,omitempty"`
	BoundsSaved    int      `json:"bounds_saved_per_hit,omitempty"`
	Calls          calls    `json:"calls"`
	Exclusive      counters `json:"exclusive"`
	InclusiveSteps int64    `json:"inclusive_steps"`
	InclusiveModel int64    `json:"inclusive_model"`
}

// Include callees in each family total, but never sum nested families.
type cost struct {
	InclusiveSteps int64    `json:"inclusive_steps"`
	InclusiveModel int64    `json:"inclusive_model"`
	Linked         int      `json:"linked"`
	Executed       int      `json:"executed"`
	Bytes          int64    `json:"bytes"`
	Calls          calls    `json:"calls"`
	Exclusive      counters `json:"exclusive"`
	GuardsSaved    int64    `json:"successful_guards_avoided"`
	BoundsSaved    int64    `json:"successful_bounds_avoided"`
}

type delta struct {
	IROps *optimization.IROperationTotals `json:"ir_operations,omitempty"`

	Added    map[string][]uint32 `json:"added,omitempty"`
	Lost     map[string][]uint32 `json:"lost,omitempty"`
	Overall  counters            `json:"overall"`
	Families map[string]*cost    `json:"families"`
}

func difference(a, b map[string][]uint32) map[string][]uint32 {
	result := map[string][]uint32{}
	for k, pcs := range a {
		for _, pc := range pcs {
			if _, ok := slices.BinarySearch(b[k], pc); !ok {
				result[k] = append(result[k], pc)
			}
		}
	}
	return result
}

func (s *summary) compare(b summary) error {
	if s.Version != b.Version || s.HasLink != b.HasLink || (s.Window == nil) != (b.Window == nil) || s.Window != nil && *s.Window != *b.Window {
		return fmt.Errorf("baseline schema, link mode or execution window differs")
	}
	d := &delta{Families: map[string]*cost{}, Overall: s.Overall}
	if cur, old := s.IROps, b.IROps; cur != nil && old != nil {
		d.IROps = &optimization.IROperationTotals{
			Variants:   cur.Variants - old.Variants,
			Before:     cur.Before - old.Before,
			After:      cur.After - old.After,
			NetRemoved: cur.NetRemoved - old.NetRemoved,
		}
	}
	if b.Source != "" && s.Source != "" {
		d.Added = difference(s.Sites, b.Sites)
		d.Lost = difference(b.Sites, s.Sites)
	}
	d.Overall.add(b.Overall, -1)
	for k, v := range s.Families {
		c := *v
		d.Families[k] = &c
	}
	for k, v := range b.Families {
		c := d.Families[k]
		if c == nil {
			c = &cost{}
			d.Families[k] = c
		}
		if v == nil {
			return fmt.Errorf("missing family %q in baseline", k)
		}
		c.InclusiveSteps -= v.InclusiveSteps
		c.InclusiveModel -= v.InclusiveModel
		c.Linked -= v.Linked
		c.Executed -= v.Executed
		c.Bytes -= v.Bytes
		c.GuardsSaved -= v.GuardsSaved
		c.BoundsSaved -= v.BoundsSaved
		c.Calls.add(v.Calls, -1)
		c.Exclusive.add(v.Exclusive, -1)
	}
	s.Difference = d
	return nil
}

// Only functions with a known boolean return convention can be watched.
// Never infer entries for inline instances or assign shared calls to a PC.
var helperName = regexp.MustCompile(`^sr_compact_(gather|irq_dma|irq_registers|interrupt|ppu_writes|proof)_[0-9a-f]{24}$`)

func family(name string) string {
	switch name {
	case "sr_begin_irq_writes", "sr_interrupt_stack_ready", "sr_try_ppu_writes", "sr_unobserved_wram":
		return name
	}
	m := helperName.FindStringSubmatch(name)
	if m == nil {
		return ""
	}
	switch m[1] {
	case "interrupt":
		return "INTERRUPT_FRAMES"
	case "gather":
		return "GATHERS"
	case "proof":
		return "SHARED_PROOF"
	}
	return strings.ToUpper(m[1])
}

func (s *summary) census(report codegen.OptimizationReport) (map[string][]string, map[string]codegen.Decision, error) {
	s.Source, s.Sites, s.Enabled = report.Source, report.Sites, report.Enabled
	s.IROps = report.IROps
	s.Counts = map[string]int{}
	for pass, pcs := range report.Sites {
		s.Counts[pass] = len(pcs)
	}
	parts := map[string][]string{}
	proofs := map[string]codegen.Decision{}
	s.Outcomes = map[string]map[string]int{}
	s.Stores = map[string]map[string]int{}
	type site struct {
		pc   uint32
		m, x uint8
		key  string
	}
	stores := map[site][]string{}
	for _, d := range report.Decisions {
		k := d.Pass + "/" + d.Lowering
		if s.Outcomes[k] == nil {
			s.Outcomes[k] = map[string]int{}
		}
		s.Outcomes[k][d.Outcome]++
		if d.Pass == "DMA_STORE" || d.Pass == "REGISTER_STORE" {
			id := site{d.PC, d.M, d.X, k}
			stores[id] = append(stores[id], d.Outcome)
		}
		if d.Helper == "" || d.Outcome != "selected" {
			continue
		}
		if d.Pass == "WRITE_PROOF" {
			if d.GuardsSaved < 0 || d.Bounds < 0 || d.SourceChecks < d.Bounds {
				return nil, nil, fmt.Errorf("invalid proof counts for %s", d.Helper)
			}
			if p, ok := proofs[d.Helper]; ok && (p.GuardsSaved != d.GuardsSaved || p.SourceChecks-p.Bounds != d.SourceChecks-d.Bounds) {
				return nil, nil, fmt.Errorf("ambiguous proof counts for %s", d.Helper)
			}
			proofs[d.Helper] = d
		} else if !slices.Contains(parts[d.Helper], d.Pass) {
			parts[d.Helper] = append(parts[d.Helper], d.Pass)
		}
	}
	// Multiple legal fallback arms are distinct choices for one store.
	for id, owners := range stores {
		if s.Stores[id.key] == nil {
			s.Stores[id.key] = map[string]int{}
		}
		slices.Sort(owners)
		s.Stores[id.key][strings.Join(slices.Compact(owners), "+")]++
	}
	return parts, proofs, nil
}

func (s *summary) link(nm io.Reader, report codegen.OptimizationReport) error {
	parts, proofs, err := s.census(report)
	if err != nil {
		return err
	}
	linked := map[string]bool{}
	scan := bufio.NewScanner(nm)
	for scan.Scan() {
		f := strings.Fields(scan.Text())
		if len(f) < 3 || len(f[len(f)-2]) != 1 || !strings.Contains("TtWw", f[len(f)-2]) {
			continue
		}
		name := f[len(f)-1]
		base, _, _ := strings.Cut(name, ".")
		kind := family(base)
		if strings.HasPrefix(base, "sr_compact_region_state_") || strings.HasPrefix(base, "sr_compact_scatter_") {
			kind = report.Helpers[base]
			if kind == "" && report.Generated != "" {
				return fmt.Errorf("linked region %s is missing from the compiler report, check build identity", base)
			}
		}
		if kind == "" {
			continue
		}
		if report.Version != 0 && strings.HasPrefix(base, "sr_compact_") && report.Helpers[base] == "" {
			return fmt.Errorf("linked helper %s is missing from the compiler report, check build identity", base)
		}
		if len(f) != 4 {
			return fmt.Errorf("need nm -S symbol sizes for %q", name)
		}
		pc, e1 := strconv.ParseUint(f[0], 16, 32)
		size, e2 := strconv.ParseUint(f[1], 16, 32)
		if e1 != nil || e2 != nil || pc == 0 || pc&1 != 0 || size == 0 || pc+size > 1<<32 {
			return fmt.Errorf("bad symbol %q", scan.Text())
		}
		h := &symbol{PC: uint32(pc), Size: uint32(size), Name: name, Family: kind, Parts: parts[base]}
		if p, ok := proofs[base]; ok {
			h.GuardsSaved = p.GuardsSaved
			h.BoundsSaved = p.SourceChecks - p.Bounds
		}
		s.Helpers = append(s.Helpers, h)
		linked[base] = true
	}
	if err := scan.Err(); err != nil {
		return err
	}
	for name := range report.Helpers {
		if !linked[name] {
			s.Unlinked = append(s.Unlinked, name)
		}
	}
	slices.Sort(s.Unlinked)
	slices.SortFunc(s.Helpers, func(a, b *symbol) int { return cmp.Or(cmp.Compare(a.PC, b.PC), cmp.Compare(a.Name, b.Name)) })
	for i, h := range s.Helpers {
		if i > 0 && h.PC-s.Helpers[i-1].PC < s.Helpers[i-1].Size {
			return fmt.Errorf("ambiguous overlapping helper %s at %08x", h.Name, h.PC)
		}
	}
	return nil
}

func (s *summary) aggregate() {
	s.Families = map[string]*cost{}
	for _, h := range s.Helpers {
		a := s.Families[h.Family]
		if a == nil {
			a = &cost{}
			s.Families[h.Family] = a
		}
		a.InclusiveSteps += h.InclusiveSteps
		a.InclusiveModel += h.InclusiveModel
		a.Linked++
		if h.Calls.Entries > 0 {
			a.Executed++
		}
		a.Bytes += int64(h.Size)
		a.Exclusive.add(h.Exclusive, 1)
		a.Calls.add(h.Calls, 1)
		a.GuardsSaved += int64(h.GuardsSaved) * h.Calls.One
		a.BoundsSaved += int64(h.BoundsSaved) * h.Calls.One
	}
}

func readJSON(path string, dst any) error {
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	if e = json.Unmarshal(b, dst); e != nil {
		return fmt.Errorf("%s: %w", path, e)
	}
	return nil
}

func run(args []string, stdout io.Writer) error {
	f := flag.NewFlagSet("optreport", flag.ContinueOnError)
	manifest := f.String("manifest", "", "matching compiler optimization manifest to annotate with runtime evidence")
	report := f.String("report", "", "v2regen --optimization-report JSON")
	nm := f.String("nm", "", "nm -S text from the exact linked executable, required for -watch or -profile")
	watch := f.String("watch", "", "write hexadecimal boolean function addresses for the host profiler")
	dir := f.String("profile", "", "ARM9 profile directory with profile.csv, returns.csv and sites.csv")
	baseline := f.String("baseline", "", "prior optreport JSON for the same workload and window")
	out := f.String("out", "-", "summary JSON path or - for stdout")
	if err := f.Parse(args); err != nil {
		return err
	}
	if (*nm == "" && (*report == "" || *watch != "" || *dir != "")) || f.NArg() != 0 {
		return fmt.Errorf("usage: optreport [-report FILE] [-nm FILE] [-watch FILE] [-profile DIR] [-baseline FILE] [-out FILE]")
	}
	var r codegen.OptimizationReport
	if *report != "" {
		if err := readJSON(*report, &r); err != nil {
			return err
		}
		if r.Version != 1 || r.Source == "" || r.Sites == nil {
			return fmt.Errorf("invalid optimization report")
		}
	}
	s := summary{Version: 1, HasLink: *nm != ""}
	if s.HasLink {
		input, err := os.Open(*nm)
		if err != nil {
			return err
		}
		defer input.Close()
		if err := s.link(input, r); err != nil {
			return err
		}
	} else if _, _, err := s.census(r); err != nil {
		return err
	}
	if *dir != "" {
		if err := s.profile(*dir); err != nil {
			return err
		}
	}
	s.aggregate()
	if *manifest != "" {
		var m optimization.Manifest
		if err := readJSON(*manifest, &m); err != nil {
			return err
		}
		if err := s.annotate(m, r); err != nil {
			return err
		}
	}
	if *baseline != "" {
		var b summary
		if err := readJSON(*baseline, &b); err != nil {
			return err
		}
		if b.Families == nil {
			return fmt.Errorf("expected an optreport summary as baseline")
		}
		if err := s.compare(b); err != nil {
			return err
		}
	}
	for _, path := range []string{*nm, *report, *baseline, *manifest} {
		if path != "" && (path == *watch || path == *out) {
			return fmt.Errorf("choose distinct input and output paths")
		}
	}
	if *watch != "" {
		if *watch == *out {
			return fmt.Errorf("watch and summary paths must differ")
		}
		if len(s.Helpers) == 0 {
			return fmt.Errorf("no linked boolean helpers to watch")
		}
		var b strings.Builder
		for _, h := range s.Helpers {
			fmt.Fprintf(&b, "%08x\n", h.PC)
		}
		if err := os.WriteFile(*watch, []byte(b.String()), 0644); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if *out == "-" {
		_, err = stdout.Write(data)
		return err
	}
	return os.WriteFile(*out, data, 0644)
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		if err == flag.ErrHelp {
			return
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
