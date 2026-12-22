package regions

import (
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

// IndexBounds returns inclusive X maxima keyed by (node, instruction) for
// accesses with 16-bit indices. The consumer must guarantee a single entry,
// decoded widths, binary arithmetic and no observer side effects, and must
// separately prove the address, bank and access width. No memory contents
// or execution counts are used. A missing bound is unknown.
func (p *Program) IndexBounds(members []int, entry int) map[[2]int]uint32 {
	if p.graph == nil || entry < 0 || entry >= len(p.graph.Nodes) {
		return nil
	}
	g := p.graph
	nodes := make(map[int]*ExpressionBlock, len(members))
	for _, id := range members {
		if id < 0 || id >= len(g.Nodes) || g.Nodes[id].Owner != g.Nodes[entry].Owner {
			return nil
		}
		nodes[id] = nil
	}
	// Revisit joins on widening, including loop backedges. If a limit
	// expands, widen that side to the machine limit to bound convergence.
	states := map[int]indexState{}
	var work []int
	reach := func(id int, in indexState) {
		if _, ok := nodes[id]; !ok {
			return
		}
		if old, ok := states[id]; ok {
			for i, v := range old {
				in[i] = v.Widen(in[i], 2)
			}
			if old == in {
				return
			}
		}
		states[id] = in
		work = append(work, id)
	}
	reach(entry, unknownIndices())
	for len(work) > 0 {
		id := work[len(work)-1]
		work = work[:len(work)-1]
		n := &g.Nodes[id]
		out := unknownIndices()
		if !n.StateBarrier && n.Boundary == "" && !n.Exit.Opaque {
			if nodes[id] == nil {
				nodes[id] = p.Block(id)
			}
			out = nodes[id].bounds(states[id], n.Start.X, nil)
		}
		for i, to := range n.Next {
			reach(to, n.refineCompare(i, out))
		}
		if n.Site != nil {
			for _, r := range n.Site.Resumes {
				reach(r.To, unknownIndices())
			}
		}
		for _, e := range n.External {
			reach(e.Target, unknownIndices())
		}
	}
	// Collect only after all incoming paths have contributed.
	result := map[[2]int]uint32{}
	for id, in := range states {
		nodes[id].bounds(in, g.Nodes[id].Start.X, result)
	}
	for key, v := range result {
		if v >= 0xffff {
			delete(result, key)
		}
	}
	return result
}

// indexState holds A, X and Y as whole words. It tracks intervals only, and
// drops congruence and gaps at every step, although Widen would settle them.
type indexState [3]value.Bounds

func unknownIndices() indexState {
	all := value.Below(2)
	return indexState{all, all, all}
}

func (s *indexState) field(r ir.Reg) *value.Bounds {
	switch r {
	case ir.A:
		return &s[0]
	case ir.X:
		return &s[1]
	case ir.Y:
		return &s[2]
	}
	return nil
}

// A word compare followed immediately by BCC/BCS constrains both paths,
// even if we know nothing about the computation before the comparison.
func (n *Node) refineCompare(edge int, out indexState) indexState {
	b, ok := n.localBranch()
	if !ok || n.StateBarrier || n.Site != nil || n.Boundary != "" || n.Exit.Opaque || len(n.Body) < 2 || b.Flag != ir.C || b.TakeIf < 0 || b.TakeIf > 1 {
		return out
	}
	f, ok := ir.CompareFacts(n.Body[len(n.Body)-2])
	if !ok || f.RegisterFirst {
		return out
	}
	src, ok := f.FlagSource()
	r := out.field(src.Reg)
	if !ok || r == nil || src.Width != 2 || src.Bound == 0 {
		return out
	}
	// Next is [fall through, taken]. The comparison alone supplies the bound.
	*r = src.Refine(value.Below(2), b.Flag, b.FlagOn(edge == 1)).Interval()
	return out
}

func (b *ExpressionBlock) bounds(s indexState, x uint8, result map[[2]int]uint32) indexState {
	if b == nil {
		return unknownIndices()
	}
	values := make([]value.Bounds, len(b.Values))
	for i, e := range b.Values {
		if e.Op == "opaque" {
			return unknownIndices()
		}
		v := e.interval(values, s)
		values[i] = v
		if e.Op == "assign" {
			*s.field(e.Reg) = v
		}
		if result == nil || x != 0 || e.Address == nil || e.Address.Index == nil || *e.Address.Index != ir.X {
			continue
		}
		// Several accesses in a fused instruction share one window. Never let
		// a smaller bound mask an unknown maximum from another access.
		k := [2]int{b.Node, e.Instruction}
		high := values[e.Args[len(e.Args)-1]].Max
		result[k] = max(result[k], high)
	}
	return s
}

func (e Expression) interval(values []value.Bounds, s indexState) value.Bounds {
	all := value.Below(2)
	if e.Op == "input" {
		if r := s.field(e.Reg); r != nil {
			return *r
		}
		if e.Reg == ir.DF {
			return value.Bounds{}
		}
		if e.Reg == ir.C {
			return value.Bounds{Max: 1}
		}
	}
	if e.Op == "const" && e.Immediate >= 0 && e.Immediate <= 0xffff {
		return value.Exactly(uint32(e.Immediate) & value.Mask(e.Width)).Interval()
	}
	if e.Op == "flag" && e.Reg == ir.C {
		return value.Bounds{Max: 1}
	}
	if e.Width == 1 {
		if e.Op == "assign" && e.Reg == ir.A { // B is preserved
			return all
		}
		return value.Below(1)
	}
	if e.Width != 2 || len(e.Args) == 0 {
		return all
	}
	a := values[e.Args[0]]
	switch e.Op {
	case "assign", "transfer":
		return a
	case "increment":
		return value.Sum(a, value.Exactly(uint32(e.Immediate)&0xffff), 0, 2).Interval()
	case "lsr", "asl":
		return ir.ShiftBounds(ir.ShiftKind(e.Op), 2, e.Immediate, a).Interval()
	}
	if len(e.Args) < 2 {
		return all
	}
	carry := int8(-1)
	decimal := false
	if fx, ok := ir.ALUFacts(ir.AluKind(e.Op)); ok && fx.CarryIn {
		if len(e.Args) != 4 {
			return all
		}
		decimal = values[e.Args[3]].Max != 0
		c := values[e.Args[2]]
		if c.Max > 1 {
			return all
		}
		if c.Known() {
			carry = int8(c.Min)
		}
	}
	return ir.ArithmeticBounds(ir.AluKind(e.Op), 2, a, values[e.Args[1]], carry, decimal).Interval()
}
