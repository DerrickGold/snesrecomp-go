package regions

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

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
				if in[i].lo < v.lo {
					v.lo = 0
				}
				if in[i].hi > v.hi {
					v.hi = 0xffff
				}
				in[i] = v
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

type wordRange struct{ lo, hi uint32 }
type indexState [3]wordRange

func unknownIndices() indexState {
	all := wordRange{0, 0xffff}
	return indexState{all, all, all}
}

func (s *indexState) field(r ir.Reg) *wordRange {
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
	ins := n.Body[len(n.Body)-2]
	c, r, ok := immediateALU(ins, ir.Compare)
	if !ok || c == 0 || c > 0xffff || out.field(r) == nil {
		return out
	}
	a := ins[2].(ir.Alu)
	if a.Width != 2 || a.Omit != 0 || a.LHS == a.RHS {
		return out
	}
	// Next is [fall through, taken]. C is clear exactly on the < path.
	if edge != b.TakeIf {
		*out.field(r) = wordRange{0, c - 1}
	} else {
		*out.field(r) = wordRange{c, 0xffff}
	}
	return out
}

func (b *ExpressionBlock) bounds(s indexState, x uint8, result map[[2]int]uint32) indexState {
	if b == nil {
		return unknownIndices()
	}
	values := make([]wordRange, len(b.Values))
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
		high := values[e.Args[len(e.Args)-1]].hi
		result[k] = max(result[k], high)
	}
	return s
}

func (e Expression) interval(values []wordRange, s indexState) wordRange {
	all := wordRange{0, 0xffff}
	if e.Op == "input" {
		if r := s.field(e.Reg); r != nil {
			return *r
		}
		if e.Reg == ir.DF {
			return wordRange{}
		}
		if e.Reg == ir.C {
			return wordRange{0, 1}
		}
	}
	if e.Op == "const" && e.Immediate >= 0 && e.Immediate <= 0xffff {
		v := uint32(e.Immediate)
		if e.Width == 1 {
			v &= 255
		}
		return wordRange{v, v}
	}
	if e.Op == "flag" && e.Reg == ir.C {
		return wordRange{0, 1}
	}
	if e.Width == 1 {
		if e.Op == "assign" && e.Reg == ir.A { // B is preserved
			return all
		}
		return wordRange{0, 255}
	}
	if e.Width != 2 || len(e.Args) == 0 {
		return all
	}
	a := values[e.Args[0]]
	switch e.Op {
	case "assign", "transfer":
		return a
	case "increment":
		return wrapped(int(a.lo)+e.Immediate, int(a.hi)+e.Immediate)
	case "lsr":
		return wordRange{a.lo >> e.Immediate, a.hi >> e.Immediate}
	case "asl":
		return wrapped(int(a.lo)<<e.Immediate, int(a.hi)<<e.Immediate)
	}
	if len(e.Args) < 2 {
		return all
	}
	b := values[e.Args[1]]
	switch e.Op {
	case "and":
		return wordRange{0, min(a.hi, b.hi)}
	case "xor":
		if b.lo == 0xffff {
			return wordRange{0xffff - a.hi, 0xffff - a.lo}
		}
	case "add", "sub":
		if values[e.Args[3]].hi != 0 {
			return all
		}
		carry := values[e.Args[2]]
		if e.Op == "sub" {
			b = wordRange{0xffff - b.hi, 0xffff - b.lo}
		}
		return wrapped(int(a.lo+b.lo+carry.lo), int(a.hi+b.hi+carry.hi))
	}
	return all
}

// Keep a modular interval only when both endpoints wrap the same number
// of times. For example [ff00,ffff]+0100 yields [0000,00ff].
func wrapped(lo, hi int) wordRange {
	if lo>>16 != hi>>16 {
		return wordRange{0, 0xffff}
	}
	return wordRange{uint32(lo) & 0xffff, uint32(hi) & 0xffff}
}
