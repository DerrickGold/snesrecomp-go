package emitter

import (
	"fmt"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

type counterPlan struct {
	p                *ir.CountedLoop
	root, last, exit decoder.DecodeKey
	heads            []uint32
}

// Check the real transfer lines in addition to the typed path. A polling
// suffix or an intervening hook must still run once per guest iteration.
func planCounters(f ir.RoutineFlow, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string, blocked []bool, clockCounters bool) []counterPlan {
	var out []counterPlan
next:
	for root, b := range f.Blocks {
		if len(b.Exit.Edges) == 0 || blocked[root] {
			continue
		}
		p := f.CountedLoopAt(root)
		if p == nil && clockCounters {
			p = f.ClockCounterAt(root)
		}
		if p == nil {
			continue
		}
		// Preserve the original lap before packing changes the order. The
		// clock owner needs the incoming PC of every real block, including
		// local jumps, even when the body becomes a single bulk operation.
		heads := make([]uint32, len(p.Nodes))
		for j, id := range p.Nodes {
			k := order[id]
			if k.PC != f.Blocks[id].PC || k.M != p.M || k.X != p.X || blocked[id] || !ordinaryTransfers(f, id, order, lines[k]) {
				continue next
			}
			heads[j] = k.PC
		}
		last := p.Nodes[len(p.Nodes)-1]
		out = append(out, counterPlan{p, order[root], order[last], order[p.Exit], heads})
	}
	return out
}

// Local graph packing may already have folded a label. Only attach a
// guarded shortcut where the root and its native exit still exist.
func emitCounters(c *codegen.CompactCatalog, clocked bool, plans []counterPlan, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string) {
	live := map[decoder.DecodeKey]bool{}
	for _, key := range order {
		live[key] = true
	}
	for _, plan := range plans {
		if !live[plan.root] || !live[plan.exit] {
			continue
		}
		var heads []uint32
		if clocked {
			heads = plan.heads
		}
		name := c.CountedLoopHelper(plan.p, plan.last.PC, heads...)
		if name == "" {
			continue
		}
		guard := fmt.Sprintf("if (%s(cpu)) { goto %s; }", name, label(plan.exit))
		lines[plan.root] = append([]string{guard}, lines[plan.root]...)
		kind := "LOOP_NATIVE"
		if c.PackBlock(plan.root.PC) {
			kind = "LOOP_PACKABLE"
		}
		c.NoteSemantic(kind, plan.root.PC)
		if action := plan.p.Clock; action != nil {
			switch {
			case action.VRAM:
				c.NoteSemantic("CLOCK_VRAM", plan.root.PC)
			case action.Shift.Count > 0:
				c.NoteSemantic("CLOCK_SHIFT", plan.root.PC)
			default:
				c.NoteSemantic("CLOCK_COUNTER", plan.root.PC)
			}
		}
		if plan.p.Fill != nil {
			c.NoteSemantic("FILL", plan.root.PC)
		}
	}
}
