package emitter

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// The IR owns the shape and the order of the exits. The backend must also
// prove that every real landing, instruction and transfer can still be moved.
type sharedPath struct {
	key   string
	plan  decisionPlan
	exits []decoder.DecodeKey
}

func planSharedPaths(f ir.RoutineFlow, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string) map[decoder.DecodeKey]sharedPath {
	if len(order) != len(f.Blocks) {
		return nil
	}
	var paths map[decoder.DecodeKey]sharedPath
	for _, candidate := range f.SharedContinuations() {
		r := candidate.Region
		root := order[r.Nodes[0]]
		plan, ok := planCheckedRegions(f, order, lines, nil, []ir.WRAMRegion{r}, true)[root]
		if !ok {
			continue
		}
		path := sharedPath{key: candidate.Key, plan: plan}
		for _, id := range candidate.Exits {
			path.exits = append(path.exits, order[id])
		}
		if paths == nil {
			paths = make(map[decoder.DecodeKey]sharedPath)
		}
		paths[root] = path
	}
	return paths
}

type SharedPathStats struct {
	Candidates, Repeated, Helpers, Sites, Blocks, Exits, ExtraEntries, Relocated, Mixed int
}

type pathSite struct {
	blocks  []*intersectionBlock
	entries []int
	exits   []decoder.DecodeKey
}
type pathGroup struct {
	sites []pathSite
	body  string
	score int
}

// Only a trace argument can depend on the owner's PC. Data operands,
// including constants that equal a guest address, retain their full value.
func pathTracePC(base, pc uint32) string {
	if pc == base {
		return "path_pc"
	}
	return fmt.Sprintf("path_pc_%x", pc-base)
}

var pathRun = regexp.MustCompile(`^    sr_compact_run_block\(cpu, sr_compact_sequence_[0-9a-f]{24}, 0x[0-9A-F]{6}u\);$`)

func pathFallback(s decisionStep, base uint32) (string, bool) {
	trace := fmt.Sprintf("    cpu_trace_block(cpu, 0x%06X);", s.key.PC)
	arg := fmt.Sprintf("0x%06Xu);", s.key.PC)
	var out strings.Builder
	for _, line := range strings.Split(strings.TrimSuffix(s.fallback, "\n"), "\n") {
		switch {
		case line == trace:
			line = "    cpu_trace_block(cpu, " + pathTracePC(base, s.key.PC) + ");"
		case pathRun.MatchString(line):
			if strings.HasSuffix(line, arg) {
				line = strings.TrimSuffix(line, arg) + pathTracePC(base, s.key.PC) + ");"
			}
		case compactModeOpcode.MatchString(line), line == "    WatchdogCheck();":
		case strings.HasPrefix(line, "    goto "), strings.HasPrefix(line, "    if (cpu->_flag_"):
			// planCheckedRegions matched the exact final transfers.
		default:
			return "", false
		}
		out.WriteString(line + "\n")
	}
	return out.String(), true
}

func validatePath(owner *intersectionOwner, path sharedPath) (pathSite, string, bool) {
	site := pathSite{exits: path.exits}
	inside := make(map[*intersectionBlock]bool)
	aliases := make(map[string]string)
	for j, s := range path.plan.steps {
		b := owner.blocks[label(s.key)]
		if b == nil || b.key != s.key || b.body != s.fallback || inside[b] {
			return pathSite{}, "", false
		}
		if _, ok := owner.selections[s.key]; ok {
			return pathSite{}, "", false
		}
		inside[b] = true
		site.blocks = append(site.blocks, b)
		aliases[b.label] = fmt.Sprintf("goto L_path_%d;", j)
	}
	for j, k := range site.exits {
		b := owner.blocks[label(k)]
		if b == nil || b.key != k || aliases[b.label] != "" {
			return pathSite{}, "", false
		}
		aliases[b.label] = fmt.Sprintf("return %du;", j)
	}
	// Preserve every externally reachable landing. Each block has its
	// own complete preflight, even if it is the first executed block.
	for j, b := range site.blocks {
		entry := j == 0 || b.entry
		for _, pred := range b.predecessors {
			entry = entry || !inside[pred]
		}
		if entry {
			site.entries = append(site.entries, j)
		}
	}

	prefix := decisionPrefixAt(path.plan, true)
	if prefix == "" {
		return pathSite{}, "", false
	}
	var body strings.Builder
	body.WriteString(prefix)
	for j, s := range path.plan.steps {
		fmt.Fprintf(&body, "  L_path_%d: ;\n", j)
		fallback, ok := pathFallback(s, site.blocks[0].key.PC)
		if !ok {
			return pathSite{}, "", false
		}
		body.WriteString(fallback)
	}
	valid := true
	text := intersectionGoto.ReplaceAllStringFunc(body.String(), func(token string) string {
		if !strings.HasPrefix(token, "goto L_") {
			return token
		}
		replacement, ok := aliases[token[len("goto "):len(token)-1]]
		if !ok {
			valid = false
		}
		return replacement
	})
	return site, text, valid
}

// ShareNativeContinuations extracts multiple-exit subgraphs even when the
// containing routines do not have identical sets of predecessors. Both
// the fast and original paths execute with the caller's guest activation.
func ShareNativeContinuations(units map[string]string, results []*FunctionResult, budget int) (string, string, SharedPathStats) {
	var stats SharedPathStats
	if budget <= 0 {
		return "", "", stats
	}
	graphs := intersectionGraphs(results)
	byGraph := make(map[*cfg.Graph]*FunctionResult)
	for _, r := range results {
		if r != nil && r.CFG != nil && len(r.sharedPaths) != 0 {
			byGraph[r.CFG] = r
		}
	}
	var files []string
	for file := range units {
		files = append(files, file)
	}
	sort.Strings(files)
	type identity struct{ ir, body string }
	index := make(map[identity]*pathGroup)
	var groups []*pathGroup
	for _, file := range files {
		for _, owner := range intersectionOwners(file, units[file], graphs) {
			r := byGraph[graphs[owner.name]]
			if r == nil {
				continue
			}
			owner.selections = r.nativeSelections
			for _, name := range sortedIntersectionLabels(owner.blocks) {
				path, ok := r.sharedPaths[owner.blocks[name].key]
				if !ok {
					continue
				}
				site, body, ok := validatePath(owner, path)
				if !ok {
					continue
				}
				stats.Candidates++
				k := identity{path.key, body}
				g := index[k]
				if g == nil {
					g = &pathGroup{body: body, score: path.plan.score}
					index[k] = g
					groups = append(groups, g)
				}
				g.sites = append(g.sites, site)
			}
		}
	}
	for _, g := range groups {
		if len(g.sites) > 1 {
			stats.Repeated++
		}
	}
	score := func(g *pathGroup) int { return (len(g.sites) - 1) * g.score }
	sort.SliceStable(groups, func(i, j int) bool { return score(groups[i]) > score(groups[j]) })
	used := make(map[*intersectionBlock]bool)
	edits := make(map[string][]compactEdit)
	declared := make(map[string]bool)
	var decls, defs strings.Builder
	for _, g := range groups {
		if stats.Helpers >= budget || len(g.sites) < 2 {
			break
		}
		var sites []pathSite
		picked := make(map[*intersectionBlock]bool)
	next:
		for _, site := range g.sites {
			for _, b := range site.blocks {
				if used[b] || picked[b] {
					continue next
				}
			}
			for _, b := range site.blocks {
				picked[b] = true
			}
			sites = append(sites, site)
		}
		if len(sites) < 2 {
			continue
		}
		for b := range picked {
			used[b] = true
		}
		writeSharedPath(&decls, &defs, declared, edits, sites, g.body, &stats)
	}
	applyCompactEdits(units, edits)
	return decls.String(), defs.String(), stats
}

func writeSharedPath(decls, defs *strings.Builder, declared map[string]bool, edits map[string][]compactEdit, sites []pathSite, body string, stats *SharedPathStats) {
	mx := func(s pathSite) uint8 { k := s.blocks[0].key; return k.M | (k.X << 1) }
	mixed := false
	pc := sites[0].blocks[0].key.PC
	relocated := false
	multiple := false
	for _, s := range sites {
		mixed = mixed || mx(s) != mx(sites[0])
		relocated = relocated || s.blocks[0].key.PC != pc
		multiple = multiple || len(s.entries) > 1
	}
	var prologue strings.Builder
	params := "CpuState *cpu"
	if mixed {
		params += ", unsigned path_mx"

	} else {
		fmt.Fprintf(&prologue, "    const unsigned path_mx = %du;\n", mx(sites[0]))
	}
	if relocated {
		params += ", uint32 path_pc"

	} else {
		fmt.Fprintf(&prologue, "    const uint32 path_pc = 0x%06Xu;\n", pc)
	}
	// Packed record tools accept literal and named PC arguments. Compute
	// relative PCs once, before any alternate entry can bypass them.
	for _, b := range sites[0].blocks[1:] {
		fmt.Fprintf(&prologue, "    const uint32 %s = path_pc + 0x%xu;\n", pathTracePC(pc, b.key.PC), b.key.PC-pc)
	}
	if multiple {
		params += ", unsigned entry"
	} else {
		prologue.WriteString("    const unsigned entry = 0;\n")
	}
	impl := prologue.String() + body
	name := compactBodyName("path", params+"\n"+impl)
	// Distinct IR groups can lower to the same implementation. Share
	// its definition only after validating each group independently.
	if !declared[name] {
		declared[name] = true
		if mixed {
			stats.Mixed++
		}
		if relocated {
			stats.Relocated++
		}
		sig := "unsigned " + name + "(" + params + ")"
		fmt.Fprintf(decls, "%s;\n", sig)
		fmt.Fprintf(defs, "\nNOINLINE %s {\n%s}\n", sig, impl)
		stats.Helpers++
		stats.Exits += len(sites[0].exits)
	}
	stats.Sites += len(sites)
	for _, site := range sites {
		stats.Blocks += len(site.blocks)
		stats.ExtraEntries += len(site.entries) - 1
		for i, b := range site.blocks {
			if !containsEntry(site.entries, i) {
				edits[b.owner.file] = append(edits[b.owner.file], compactEdit{b.span.begin, b.span.end, ""})
				continue
			}
			call := name + "(cpu"
			if mixed {
				call += fmt.Sprintf(", %du", mx(site))
			}
			if relocated {
				call += fmt.Sprintf(", 0x%06Xu", site.blocks[0].key.PC)
			}
			if multiple {
				call += fmt.Sprintf(", %du", i)
			}
			call += ")"
			var stub strings.Builder
			if len(site.exits) == 2 {
				fmt.Fprintf(&stub, "    if (%s) { goto %s; }\n    goto %s;\n", call, label(site.exits[1]), label(site.exits[0]))
			} else {
				fmt.Fprintf(&stub, "    switch (%s) {\n", call)
				for j, k := range site.exits {
					fmt.Fprintf(&stub, "    case %du: goto %s;\n", j, label(k))
				}
				stub.WriteString("    default: abort();\n    }\n")
			}
			edits[b.owner.file] = append(edits[b.owner.file], compactEdit{b.span.statements, b.span.end, stub.String()})
		}
	}
}
