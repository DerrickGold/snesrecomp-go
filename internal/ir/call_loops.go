package ir

import "github.com/DerrickGold/snesrecomp-go/internal/ir/value"

// Bound compile-time abstract execution. Generated code gets a loop,
// never a copy of the body for each iteration.
const maxSummaryTrips = 256

// Reuse the counted-loop induction proof. Require a single external
// predecessor which defines the index unconditionally. Count with the
// exact index modulus, including the final increment and comparison.
func (f RoutineFlow) fixedTripCount(i int) int {
	if i == f.Entry {
		return 0
	}
	p := f.CountedLoopAt(i)
	if p == nil || len(p.Nodes) != 1 {
		return 0
	}
	pred := -1
	for j, b := range f.Blocks {
		if j == i {
			continue
		}
		for _, e := range b.Exit.Edges {
			if e.Target != i {
				continue
			}
			if pred != -1 || len(b.Exit.Edges) != 1 || b.Exit.Frame != NoFrame || b.Exit.Call != nil {
				return 0
			}
			pred = j
		}
	}
	if pred < 0 {
		return 0
	}
	var v uint32
	known := false
	for _, ins := range f.Blocks[pred].Instructions {
		if r, value, ok := indexLiteral(ins); ok && r == p.Counter {
			v, known = value, true
			continue
		}
		for _, op := range ins {
			effect, ok := scalarEffects(op)
			if !ok || effect.write.Has(p.Counter) {
				known = false
			}
		}
	}
	if p.X > 1 {
		return 0
	}
	mask := value.Mask(IndexWidth(p.X))
	if !known || v > mask {
		return 0
	}
	for trip := 1; trip <= maxSummaryTrips; trip++ {
		v = uint32(int(v)+p.Delta) & mask
		if p.Negative && v > mask/2 || !p.Negative && v == p.Limit {
			return trip
		}
	}
	return 0
}

// TerminatedCopy is a guarded load/compare/exit, store and advance
// cycle. The final load and compare still execute in the scalar graph.
// A bounded WRAM preflight must succeed before the first copied byte.
type TerminatedCopy struct {
	Source, Destination SegRef
	Width               int
	IndexWidth          int
	Stop                uint32
}

func (f RoutineFlow) terminatedCopy() *LeafSummary {
	if len(f.Blocks) != 3 || f.Entry != 0 {
		return nil
	}
	head := f.Blocks[0]
	n, ok := f.PackedBody(0)
	if !ok || n != 2 || len(head.Exit.Edges) != 2 {
		return nil
	}
	h := head.Instructions
	br := h[2][0].(CondBranch)
	if br.Flag != ZF || br.TakeIf != 1 {
		return nil
	}
	body, exit := head.Exit.Edges[0].Target, head.Exit.Edges[1].Target
	if body == exit || body == 0 || exit == 0 {
		return nil
	}
	b := f.Blocks[body]
	tail := f.Blocks[exit]
	n, ok = f.PackedBody(body)
	if !ok || n != 3 || len(b.Exit.Edges) != 1 || b.Exit.Edges[0].Target != 0 ||
		len(tail.Instructions) != 1 || len(tail.Instructions[0]) != 1 || tail.Exit.Frame != CallerFrame ||
		tail.Exit.Call != nil || tail.Exit.Opaque || len(tail.Exit.Edges) != 0 {
		return nil
	}
	ret, ok := tail.Instructions[0][0].(Return)
	if !ok || tail.Exit.Return == nil || ret != *tail.Exit.Return || ret.OwnFrameWord || ret.Interrupt {
		return nil
	}
	t := b.Instructions
	if len(h[0]) != 3 || len(h[1]) != 3 || len(t[0]) != 2 || len(t[1]) != 1 || len(t[2]) != 1 {
		return nil
	}
	l, a := LoadFacts(h[0])
	load, dst := l.Read, l.Destination
	w := AccumulatorWidth(head.M)
	if !a || l.Immediate || !l.NZ || load.Out.ID < 0 || load.Width != w || load.SitePC != 0 || load.SiteParameter != nil || dst.Reg != A || dst.Width != w {
		return nil
	}
	compare, q := CompareFacts(h[1])
	constant, acc := compare.Literal, compare.Reg
	if !q || !compare.Immediate || acc.Reg != A || acc.Out.ID < 0 || constant.Out.ID < 0 || constant.Width != w || constant.Value >= 1<<uint(w*8) || compare.ALU.Omit != 0 {
		return nil
	}
	st, ok := StoreFacts(t[0])
	store := st.Write
	if !ok || st.Immediate || st.Source.Reg != A || st.Source.Out.ID < 0 || store.Width != w {
		return nil
	}
	for _, s := range []SegRef{load.Seg, store.Seg} {
		if s.Kind != AbsoluteBank || s.Bank != nil || s.AddressParameter != nil || s.Offset > 0xffff ||
			s.Index == nil || *s.Index != X && *s.Index != Y {
			return nil
		}
	}
	if *load.Seg.Index == *store.Seg.Index {
		return nil
	}
	i, first := t[1][0].(IncReg)
	j, second := t[2][0].(IncReg)
	if !first || !second || i.Delta != w || j.Delta != w || i.Reg == j.Reg ||
		i.Reg != X && i.Reg != Y || j.Reg != X && j.Reg != Y {
		return nil
	}
	cp := &TerminatedCopy{load.Seg, store.Seg, w, IndexWidth(head.X), constant.Value}
	final := [][]Op{{ConstI{Width: w, Value: constant.Value, Out: load.Out}, dst, h[0][2]}, h[1]}
	node := LeafNode{Copy: cp, PC: tail.PC, Body: final, Next: LeafReturn}
	s := &LeafSummary{Graph: &LeafGraph{Nodes: []LeafNode{node}}, M: head.M, X: head.X, Long: ret.Long}
	s.Memory.Body = 5
	if !f.proveLeafPaths(s) {
		return nil
	}
	return s
}
