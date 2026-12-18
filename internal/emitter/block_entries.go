package emitter

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Keep both the pre-layout indices for packed interiors and stable keys
// for the surviving heads. A special transfer or injected hook anywhere
// in the block invalidates its witness, even for otherwise transparent IR.
func planBlockEntries(f ir.RoutineFlow, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string, blocked []bool) ([]bool, map[decoder.DecodeKey]bool) {
	if len(f.Blocks) != len(order) || len(blocked) != len(order) {
		return nil, nil
	}
	ordinary := make([]bool, len(order))
	for i, k := range order {
		b := f.Blocks[i]
		if b.PC != k.PC || b.M != k.M || b.X != k.X {
			return nil, nil
		}
		if blocked[i] {
			continue
		}
		n, ok := f.EntryBody(i)
		body := lines[k]
		if !ok || !exactTransferLines(f, i, order, body, n) {
			continue
		}
		ordinary[i] = ordinaryDecisionOps(body[:len(body)-len(b.Exit.Edges)])
	}
	skip := f.RedundantEntries(ordinary)
	keys := make(map[decoder.DecodeKey]bool)
	for i, omit := range skip {
		if omit {
			keys[order[i]] = true
		}
	}
	return skip, keys
}

// Keep the original marker through the sharing and pricing passes.
// A private site belongs to one exact function and M/X label. A shared
// fragment can drop a marker only if every contributing site permits it.
type entryHead struct{ before, after string }

func collectEntryHeads(c *codegen.CompactCatalog, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string, skip map[decoder.DecodeKey]bool) map[string]entryHead {
	if len(skip) == 0 {
		return nil
	}
	heads := make(map[string]entryHead)
	for _, k := range order {
		body := lines[k]
		if !skip[k] || len(body) == 0 || strings.HasPrefix(body[0], "if (sr_compact_region_state_") || strings.HasPrefix(body[0], "if (sr_compact_scatter_") || strings.HasPrefix(body[0], "switch (sr_compact_region_state_") || strings.HasPrefix(body[0], "switch (sr_compact_clock_window_") || strings.HasPrefix(body[0], "if (sr_compact_counted_loop_") || strings.HasPrefix(body[0], "for (uint32 _brk_pc = ") {
			continue
		}
		var h entryHead
		if strings.HasPrefix(body[0], "sr_compact_run_block(cpu, ") {
			bare, ok := c.BareRun(body[0], k.PC)
			if !ok {
				continue
			}
			h = entryHead{"    " + body[0] + "\n", "    " + bare + "\n"}
			c.NoteSemantic("ENTRY_RUN", k.PC)
		} else {
			h.before = fmt.Sprintf("    cpu_trace_block(cpu, 0x%06X);\n    WatchdogCheck();\n", k.PC&0xffffff)
			c.NoteSemantic("ENTRY_NATIVE", k.PC)
		}
		heads[label(k)] = h
	}
	return heads
}

func entryPlans(results []*FunctionResult) map[string]map[string]entryHead {
	var plans map[string]map[string]entryHead
	for _, r := range results {
		if r == nil || len(r.entryHeads) == 0 {
			continue
		}
		if m := compactFunction.FindStringSubmatch(r.Source); m != nil {
			if plans == nil {
				plans = make(map[string]map[string]entryHead)
			}
			plans[m[1]] = r.entryHeads
		}
	}
	return plans
}

func (node *intersectionNode) entryFragment() string {
	first := node.sites[0]
	h := first.owner.entryHeads[first.label]
	if h.before == "" || !strings.HasPrefix(first.body, h.before) {
		return first.body
	}
	for _, site := range node.sites[1:] {
		if site.owner.entryHeads[site.label] != h || !strings.HasPrefix(site.body, h.before) {
			return first.body
		}
	}
	return h.after + first.body[len(h.before):]
}

// ElideBlockEntries runs after outlining. Recheck both the original label
// and its exact literal marker. A redirected label, parameterized helper
// or inserted prefix keeps the original observation point.
func ElideBlockEntries(results []*FunctionResult, files map[string]string) {
	plans := entryPlans(results)
	if len(plans) == 0 {
		return
	}
	edits := map[string][]compactEdit{}
	for file, src := range files {
		for _, m := range compactFunction.FindAllStringSubmatchIndex(src, -1) {
			heads := plans[src[m[2]:m[3]]]
			if len(heads) == 0 {
				continue
			}
			start := m[1]
			end := strings.Index(src[start:], "\n}\n")
			if end < 0 {
				continue
			}
			body := src[start : start+end+1]
			for _, pos := range compactRegionLabel.FindAllStringSubmatchIndex(body, -1) {
				h := heads[body[pos[2]:pos[3]]]
				if h.before == "" || !strings.HasPrefix(body[pos[1]:], h.before) {
					continue
				}
				at := start + pos[1]
				edits[file] = append(edits[file], compactEdit{begin: at, end: at + len(h.before), text: h.after})
			}
		}
	}
	applyCompactEdits(files, edits)
}
