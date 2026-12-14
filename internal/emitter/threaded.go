package emitter

import (
	"fmt"
	"sort"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Delay assembling the common body until cold-entry exposure has finished.
// That pass may re-emit an owner with extra entry selectors.
type threadedBody struct {
	plan    *ir.ThreadedPlan
	entries []string
	lines   []string
}

func threadedName(key ir.HandlerKey) string {
	return fmt.Sprintf("sr_threaded_%06X_M%dX%d", key.Address, key.M, key.X)
}

func (r *FunctionResult) threadedCall(plan *ir.ThreadedPlan, entry decoder.DecodeKey, body []string, region *RegionBodyOptions) string {
	b := &threadedBody{plan: plan, lines: body}
	r.threaded = b
	base := plan.Selector << 16
	b.entries = []string{fmt.Sprintf("    case %du: goto %s;", base, label(entry))}
	selector := fmt.Sprintf("%du", base)
	if region != nil {
		selector += " + _region_entry"
		for _, e := range region.Entries {
			k := decoder.DecodeKey{PC: entry.PC&0xff0000 | uint32(e.PC), M: e.M, X: e.X}
			b.entries = append(b.entries, fmt.Sprintf("    case %du: goto %s;", base+int(e.Selector), label(k)))
		}
	}
	return fmt.Sprintf("  return %s(cpu, _entry_s, _hrv, %s);", threadedName(plan.Owner), selector)
}

// JoinThreadedBodies emits direct label edges inside a single C function.
// Entry wrappers and any exposed internal selectors remain registry targets.
// Each handler retains its own locals and ordinary fallback exits.
func JoinThreadedBodies(results []*FunctionResult) (int, int, error) {
	groups := map[ir.HandlerKey][]*FunctionResult{}
	for _, r := range results {
		if r != nil && r.threaded != nil {
			k := r.threaded.plan.Owner
			groups[k] = append(groups[k], r)
		}
	}
	count := 0
	for k, group := range groups {
		sort.Slice(group, func(i, j int) bool { return group[i].threaded.plan.Selector < group[j].threaded.plan.Selector })
		lines := []string{fmt.Sprintf("RecompReturn %s(CpuState *cpu, uint16 _entry_s, uint8 _hrv, uint32 _selector) {", threadedName(k)),
			"  RecompReturn _pending_skip = RECOMP_RETURN_NORMAL;", "  (void)_pending_skip;", "  switch (_selector) {"}
		for i, r := range group {
			b := r.threaded
			if i != b.plan.Selector || len(group) < 2 {
				return 0, 0, fmt.Errorf("incomplete threaded group %s", threadedName(k))
			}
			lines = append(lines, b.entries...)
			for _, guards := range b.plan.Guards {
				count += len(guards)
			}
		}
		lines = append(lines, "    default: abort();", "  }")
		for _, r := range group {
			lines = append(lines, "  {")
			lines = append(lines, r.threaded.lines...)
			lines = append(lines, "    RecompStackPop();", "    return RECOMP_RETURN_NORMAL;", "  }")
			r.threaded = nil
		}
		lines = append(lines, "}")
		group[0].Source += "\n" + strings.Join(lines, "\n") + "\n"
	}
	return len(groups), count, nil
}
