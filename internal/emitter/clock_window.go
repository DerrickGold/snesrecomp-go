package emitter

import (
	"fmt"
	"sort"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Fold the same original instruction costs used by the block-clock table.
// Changing M mid-block is allowed. Every ordinary instruction and incoming
// width needs to be present, even if the optimizer simplified its IR.
func windowCost(b *cfg.Block, node ir.FlowBlock) (codegen.ClockWindowBlock, bool) {
	var out codegen.ClockWindowBlock
	if b == nil || b.Lead != node.PC || len(b.Instructions) == 0 || len(b.Instructions) != len(node.Instructions) {
		return out, false
	}
	pc, m, x := node.PC, node.M, node.X
	for _, d := range b.Instructions {
		if out.Cost.Stop || d == nil || d.Key.PC != pc || d.Key.M != m || d.Key.X != x || !d.Instruction.MatchesWidth(m, x) {
			return out, false
		}
		ins := d.Instruction
		cost := cpu65816.EstimateClocks(ins, m, x)
		out.Cost.Base += cost.Base
		out.Cost.DirectPage += cost.DirectPage
		out.Cost.IORebate += cost.IORebate
		out.Cost.Taken, out.Cost.Stop = cost.Taken, cost.Stop
		pc += uint32(ins.Length)
		switch ins.Opcode {
		case 0xc2:
			m &^= uint8(ins.Operand>>5) & 1
			x &^= uint8(ins.Operand>>4) & 1
		case 0xe2:
			m |= uint8(ins.Operand>>5) & 1
			x |= uint8(ins.Operand>>4) & 1
		}
	}
	out.End = pc
	if pc>>16 != node.PC>>16 {
		return out, false
	}
	for _, edge := range node.Exit.Edges {
		if edge.M != m || edge.X != x || edge.Kind == ir.FlowNext && edge.PC != pc || edge.PC > node.PC && edge.PC < pc {
			return out, false
		}
	}
	return out, true
}

func (result *FunctionResult) emitClockWindows(c *codegen.CompactCatalog, f ir.RoutineFlow, g *cfg.Graph, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string, barriers []bool, loops []counterPlan) (bool, error) {
	if len(f.Blocks) != len(order) || len(order) < ir.ClockRegionMinBranches {
		return false, nil
	}
	blocked := append([]bool(nil), barriers...)
	for _, p := range loops {
		for _, i := range p.p.Nodes {
			blocked[i] = true
		}
	}
	estimates := make([]codegen.ClockWindowBlock, len(order))
	for i, k := range order {
		if blocked[i] {
			continue
		}
		node := f.Blocks[i]
		body, _, ok := ir.ClockBody(node)
		if !ok || k.PC != node.PC || k.M != node.M || k.X != node.X {
			blocked[i] = true
			continue
		}
		for _, edge := range node.Exit.Edges {
			if edge.Target >= len(order) {
				blocked[i] = true
			}
		}
		if blocked[i] || !exactTransferLines(f, i, order, lines[k], len(body)) {
			blocked[i] = true
			continue
		}
		estimates[i], ok = windowCost(g.Blocks[k], node)
		blocked[i] = !ok
	}
	emitted := false
	for _, r := range f.ClockRegions(blocked) {
		// The same cycle may occur in multiple owners in different orders.
		// Keep the entry but number the other continuations by guest state.
		tail := r.Nodes[1:]
		sort.SliceStable(tail, func(i, j int) bool {
			a, b := order[tail[i]], order[tail[j]]
			if a.PC != b.PC {
				return a.PC < b.PC
			}
			if a.M != b.M {
				return a.M < b.M
			}
			return a.X < b.X
		})
		costs := make(map[int]codegen.ClockWindowBlock, len(r.Nodes))
		resume := make(map[int]int, len(r.Nodes))
		var dest []int
		add := func(i int) {
			if resume[i] == 0 {
				dest = append(dest, i)
				resume[i] = len(dest)
			}
		}
		for _, i := range r.Nodes {
			costs[i] = estimates[i]
			add(i)
		}
		for _, i := range r.Nodes {
			for _, edge := range f.Blocks[i].Exit.Edges {
				add(edge.Target)
			}
		}
		// Every possible suspension needs a live fallback label. Limit
		// duplication including the external exits, not just the cycle.
		if len(dest) > 64 {
			continue
		}
		name, err := c.ClockWindowHelper(f, r.Nodes, costs, resume)
		if err != nil {
			return false, err
		}
		if name == "" {
			continue
		}
		var s strings.Builder
		fmt.Fprintf(&s, "switch (%s(cpu)) {", name)
		for _, i := range dest {
			fmt.Fprintf(&s, " case %du: goto %s;", resume[i], label(order[i]))
			barriers[i] = true
		}
		s.WriteString(" }")
		root := order[r.Nodes[0]]
		if result.clockRestarts == nil {
			result.clockRestarts = make(map[decoder.DecodeKey][]decoder.DecodeKey)
		}
		for _, i := range dest {
			result.clockRestarts[root] = append(result.clockRestarts[root], order[i])
		}
		lines[root] = append([]string{s.String()}, lines[root]...)
		c.NoteSemantic("CLOCK_WINDOW", root.PC)
		emitted = true
	}
	return emitted, nil
}
