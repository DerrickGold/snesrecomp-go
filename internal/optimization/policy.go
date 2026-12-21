package optimization

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Dependencies are shared with the legacy semantic parser. The runtime
// contract is a prerequisite, never a consequence of requesting a pass.
var semantic = map[string][]string{
	"semantic-rounds":   {"search-logic", "fusion", "forward"},
	"semantic-compact":  nil,
	"region-countdown":  {"region-memory"},
	"region-stack":      {"region-memory"},
	"region-multi-exit": {"region-exits"},
	"search-logic":      nil,
	"predicate-ir":      {"beam-polls"},

	"algorithm-fill":      {"algorithm-loops"},
	"algorithm-dispatch":  {"algorithm-loops"},
	"algorithm-loops":     {"algorithm-ir", "graph-state", "region-memory"},
	"algorithm-ir":        nil,
	"ipl-streams":         {"algorithm-ir"},
	"word-streams":        {"algorithm-ir"},
	"graph-state":         nil,
	"region-profit":       {"graph-state", "region-state"},
	"share-region-bodies": {"region-state"},
	"share-call-exits":    nil,
	"region-memory":       {"region-lookups"},
	"region-lookups":      {"region-traversal"},
	"region-traversal":    {"region-exits"},
	"region-exits":        {"region-addresses"},
	"region-addresses":    {"region-state"},
	"region-state":        nil,
	"shared-proofs":       nil,
	"interrupt-dma":       nil,
	"interrupt-registers": nil,
	"interrupt-routes":    {"interrupt-dispatch", "interrupt-phases", "interrupt-calls"},
	"interrupt-dispatch":  nil,
	"interrupt-phases":    nil,
	"interrupt-calls":     nil,
	"interrupt-frames":    nil,
	"beam-polls":          nil,
	"ppu-writes":          nil,
	"gathers":             nil,
	"entries":             nil,
	"callbacks":           {"shared-calls"},
	"shared-calls":        {"proofs", "share-call-exits"},
	"proofs":              {"nested"},
	"nested":              {"calls", "graphs", "boundaries"},
	"loops":               {"scalars"},
	"chains":              nil,
	"profit":              {"boundaries"},
	"boundaries":          {"live"},
	"live":                nil,
	"partial":             {"graphs"},
	"graphs":              {"scalars", "summaries"},
	"scalars":             nil,
	"summaries":           nil,
	"calls":               {"summaries"},
	"library":             nil,
	"forward":             nil,
	"fusion":              nil,
}

var portable = []string{"prune-proven-call-mx", "share-return-blocks", "outline-function-entry", "dead-nz"}
var sharing = []string{"outline-tail-transfers", "share-intersections", "share-ir-routines", "share-resolved-dispatch"}
var packing = []string{"packed-narrow", "packed-flow", "packed-literals", "packed-families"}

// Keep the parser and the pass list in both drivers' help in sync.
var passNames = func() []string {
	names := slices.Concat(sortedKeys(semantic), portable, sharing, packing,
		[]string{"packed-runs", "native-relocated-loops", "direct-routes", "tuned-ir", "composed-ir", "direct-wram", "promote-state", "promote-check", "promote-dispatch", "promote-leaves", "promote-returns", "promote-records", "promote-loop-records", "drop-unreached"})
	slices.Sort(names)
	return names
}()

// PassNames lists the accepted -f overrides in help order.
func PassNames() []string { return slices.Clone(passNames) }

func known(name string) bool {
	_, ok := slices.BinarySearch(passNames, name)
	return ok
}

// SemanticPasses returns the closed set accepted by the lowering backend.
func SemanticPasses(value string) ([]string, error) {
	if value == "" {
		return nil, nil
	}
	seen := map[string]bool{}
	var add func(string) error
	add = func(s string) error {
		deps, ok := semantic[s]
		if !ok {
			return fmt.Errorf("--experimental-semantic-ir: unknown pass %q", s)
		}
		if !seen[s] {
			seen[s] = true
			for _, dep := range deps {
				if err := add(dep); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, s := range strings.Split(value, ",") {
		if err := add(s); err != nil {
			return nil, err
		}
	}
	return sortedKeys(seen), nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (r Request) Compact() bool { return r.Level == "Os" || r.Level == "Oz" }

type Target struct {
	Compact, Shipping, HasNativeExceptions bool
	// The standalone switches remain strict, including legacy diagnostics.
	Explicit map[string]bool
	Semantic string
}

type Pass struct {
	Name        string   `json:"name"`
	RequestedBy []string `json:"requested_by"`
	Requires    []string `json:"requires,omitempty"`
	Enabled     bool     `json:"enabled"`
	Skipped     string   `json:"skipped,omitempty"`
	StaticCount *int     `json:"static_count,omitempty"`
	Exercised   *bool    `json:"exercised"`
}

type Plan struct {
	Level    string          `json:"level"`
	Compact  bool            `json:"compact_code"`
	Profile  string          `json:"profile"`
	Passes   []Pass          `json:"passes"`
	Enabled  map[string]bool `json:"-"`
	Semantic string          `json:"-"`
}

func requirements(name string) []string {
	if deps, ok := semantic[name]; ok {
		req := append([]string{"compact-code", "shipping"}, deps...)
		switch name {
		case "summaries", "loops", "chains", "entries":
			req = append(req, "outline-function-entry")
		case "calls", "share-call-exits":
			req = append(req, "direct-routes")
		}
		return req
	}
	switch {
	case name == "share-ir-routines":
		return []string{"compact-code", "outline-function-entry"}
	case slices.Contains(sharing, name), name == "tuned-ir", name == "packed-runs":
		return []string{"compact-code"}
	case name == "native-relocated-loops":
		return []string{"compact-code", "packed-runs"}
	case name == "composed-ir":
		return []string{"tuned-ir", "dead-nz"}
	case name == "promote-state":
		return []string{"outline-function-entry"}
	case name == "drop-unreached":
		return []string{"promote-state"} // whose trace it goes by
	case name == "promote-loop-records":
		return []string{"promote-leaves", "promote-records"}
	case name == "promote-check", name == "promote-dispatch", name == "promote-leaves", name == "promote-returns", name == "promote-records":
		return []string{"promote-state"}
	case name == "direct-routes", name == "direct-wram":
		return []string{"compact-code", "shipping"}
	case slices.Contains(packing, name):
		req := []string{"compact-code", "shipping", "packed-runs"}
		if name == "packed-flow" {
			req = append(req, "outline-function-entry")
		}
		return req
	}
	return nil
}

func Resolve(r Request, t Target) (Plan, error) {
	p := Plan{Passes: []Pass{}, Level: r.Level, Compact: t.Compact || r.Compact(), Profile: "diagnostic", Enabled: map[string]bool{}}
	if t.Shipping {
		p.Profile = "shipping"
	}
	if t.Shipping && !p.Compact {
		return p, fmt.Errorf("--profile=shipping requires --compact-code, -Os or -Oz")
	}
	requested := map[string][]string{}
	add := func(origin string, names ...string) {
		for _, n := range names {
			if !slices.Contains(requested[n], origin) {
				requested[n] = append(requested[n], origin)
			}
		}
	}
	switch r.Level {
	case "":
		p.Level = "legacy"
	case "O0", "Os":
	case "O1", "O2", "O3":
		add(r.Level, portable...)
		if r.Level != "O1" {
			add(r.Level, "beam-polls", "promote-dispatch", "promote-leaves", "promote-records", "promote-loop-records")
			add(r.Level, "promote-state", "graph-state", "region-memory", "region-profit", "share-region-bodies")
			// An optimization level never changes the port's call dispatch ABI.
			if t.Explicit["direct-routes"] || slices.Contains(r.Overrides, "direct-routes") {
				add(r.Level, "share-call-exits")
			}
		}
		if r.Level == "O3" {
			add(r.Level, "algorithm-loops", "algorithm-fill", "promote-returns")
		}
	case "Oz":
		add(r.Level, "packed-runs")
		add(r.Level, packing...)
	default:
		return p, fmt.Errorf("unknown optimization level %q", r.Level)
	}
	if p.Compact {
		if t.Shipping {
			add("shipping", "direct-wram")
		}
		add("compact-code", portable...)
		add("compact-code", sharing...)
		if t.HasNativeExceptions {
			add("compact-hot-pcs.txt", "packed-runs")
		}
	}
	if _, err := SemanticPasses(t.Semantic); err != nil {
		return p, err
	}
	if t.Semantic != "" {
		add("--experimental-semantic-ir", strings.Split(t.Semantic, ",")...)
	}
	for _, n := range sortedKeys(t.Explicit) {
		if t.Explicit[n] {
			add("legacy", n)
		}
	}
	override := map[string]bool{}
	for _, v := range r.Overrides {
		name := strings.TrimPrefix(v, "no-")
		if !known(name) {
			return p, fmt.Errorf("unknown optimization %q", v)
		}
		override[name] = name == v
	}
	for _, name := range sortedKeys(override) {
		if override[name] {
			add("-f"+name, name)
		} else {
			add("-fno-"+name, name)
		}
	}
	// Resolve disabled prerequisites before re-expanding semantic options.
	// A disabled pass can never be resurrected through a higher-level pass.
	packingRequested := t.HasNativeExceptions || r.Level == "Oz"
	if on, set := override["packed-runs"]; set {
		packingRequested = on
	}
	seen := map[string]bool{}
	var visit func(string) bool
	visit = func(n string) bool {
		if n == "compact-code" {
			return p.Compact
		}
		if n == "shipping" {
			return t.Shipping
		}
		if seen[n] {
			return p.Enabled[n]
		}
		seen[n] = true
		row := Pass{Name: n, Requires: requirements(n)}
		if n == "chains" && packingRequested {
			// The packed form of the chain pass joins successors in the stream.
			row.Requires = append(row.Requires, "packed-flow")
		}
		if on, set := override[n]; set && !on {
			row.Skipped = "disabled by -fno-" + n
		} else {
			for _, d := range row.Requires {
				// Formatting alone must never switch a native build to records.
				if d == "packed-runs" && !t.HasNativeExceptions && r.Level != "Oz" && !override[d] {
					row.Skipped = "requires packed-runs"
					break
				}
				if d != "compact-code" && d != "shipping" {
					add(n, d)
				}
				if !visit(d) {
					row.Skipped = "requires " + d
					break
				}
			}
		}
		row.Enabled = row.Skipped == ""
		p.Enabled[n] = row.Enabled
		p.Passes = append(p.Passes, row)
		return row.Enabled
	}
	for _, name := range sortedKeys(requested) {
		visit(name)
	}
	slices.SortFunc(p.Passes, func(a, b Pass) int { return strings.Compare(a.Name, b.Name) })
	var enabled []string
	for i := range p.Passes {
		row := &p.Passes[i]
		row.RequestedBy = requested[row.Name]
		if _, ok := semantic[row.Name]; ok && row.Enabled {
			enabled = append(enabled, row.Name)
		}
		if override[row.Name] && !row.Enabled {
			return p, fmt.Errorf("-f%s %s", row.Name, row.Skipped)
		}
	}
	p.Semantic = strings.Join(enabled, ",")
	return p, nil
}

// IROperationTotals measures top-level IR operations in the final routine
// variants across the semantic passes. NetRemoved is signed because a rewrite
// can introduce more operations than it replaces.
type IROperationTotals struct {
	Variants   int `json:"variants"`
	Before     int `json:"before"`
	After      int `json:"after"`
	NetRemoved int `json:"net_removed"`
}

type Manifest struct {
	IROps *IROperationTotals `json:"ir_operations,omitempty"`

	Version  int            `json:"version"`
	Banks    []string       `json:"selected_banks,omitempty"`
	Settings map[string]any `json:"other_settings,omitempty"`
	Plan
	Generated string         `json:"generated_sha256"`
	Source    string         `json:"semantic_sha256"`
	Overrides []string       `json:"overrides,omitempty"`
	Runtime   string         `json:"runtime_evidence"`
	Events    map[string]int `json:"static_events,omitempty"`
}
