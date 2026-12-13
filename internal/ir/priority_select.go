package ir

// PrioritySelect describes two cursor loads with empty-list sentinels,
// followed by an unsigned comparison of the keys of the two heads.
// A cursor is absolute, the links are direct-page indexed. A key load
// never occurs unless both heads are present.
type PrioritySelect struct {
	Left, Right                                         SelectHead
	KeyX, KeyY                                          uint32
	EmptyLeft, NonemptyLeft, CompareKeys                int
	BothEmpty, LeftOnly, RightOnly, LeftWins, RightWins int
}
type SelectHead struct{ Cursor, Link, Sentinel uint32 }

func (f RoutineFlow) branchAt(i int, n int, cond CondBranch) (int, int, bool) {
	if i < 0 || i >= len(f.Blocks) {
		return 0, 0, false
	}
	b := f.Blocks[i]
	if b.M != 0 || b.X != 0 || len(b.Instructions) != n || len(b.Instructions[n-1]) != 1 ||
		b.Exit.Frame != NoFrame || b.Exit.Opaque || b.Exit.Return != nil || b.Exit.Call != nil ||
		len(b.Exit.Edges) != 2 {
		return 0, 0, false
	}
	if last, ok := b.Instructions[n-1][0].(CondBranch); !ok || last != cond {
		return 0, 0, false
	}
	next, taken := b.Exit.Edges[0], b.Exit.Edges[1]
	for _, e := range b.Exit.Edges {
		if e.Target < 0 || e.Target >= len(f.Blocks) || e.M != 0 || e.X != 0 {
			return 0, 0, false
		}
		dst := f.Blocks[e.Target]
		if dst.PC != e.PC || dst.M != 0 || dst.X != 0 {
			return 0, 0, false
		}
	}
	return next.Target, taken.Target, next.Kind == FlowNext && taken.Kind == FlowTaken
}

func selectRead(ops []Op, kind SegKind, index Reg) (Read, bool) {
	if len(ops) != 3 {
		return Read{}, false
	}
	r, ok := ops[0].(Read)
	if !ok || r.SitePC != 0 || r.SiteParameter != nil || r.Width != 2 || r.Seg.Kind != kind ||
		r.Seg.Bank != nil || r.Seg.AddressParameter != nil || r.Seg.Offset > 0x1ffe ||
		(kind == Direct && r.Seg.Offset > 255) {
		return Read{}, false
	}
	if index == "" {
		return r, r.Seg.Index == nil
	}
	return r, r.Seg.Index != nil && *r.Seg.Index == index
}
func selectLoad(ops []Op, kind SegKind, index, dst Reg) (uint32, bool) {
	r, ok := selectRead(ops, kind, index)
	if !ok {
		return 0, false
	}
	w, wok := ops[1].(WriteReg)
	nz, nok := ops[2].(SetNZ)
	return r.Seg.Offset, wok && w.Reg == dst && w.Src == r.Out && (w.Width == 0 || w.Width == 2) &&
		nok && nz.Src == r.Out && nz.Width == 2
}

func selectCompare(ops []Op, reg Reg, rhs Value) bool {
	rd, ok := ops[1].(ReadReg)
	cmp, cok := ops[2].(Alu)
	return ok && rd.Reg == reg && rd.Out != rhs && cok && cmp.Kind == Compare && cmp.Width == 2 &&
		cmp.LHS == rd.Out && cmp.RHS == rhs && cmp.Out == nil
}

func selectHead(ins [][]Op) (SelectHead, bool) {
	if len(ins) != 4 || len(ins[2]) != 3 {
		return SelectHead{}, false
	}
	cur, a := selectLoad(ins[0], AbsoluteBank, "", X)
	link, b := selectLoad(ins[1], Direct, X, Y)
	c, ok := ins[2][0].(ConstI)
	return SelectHead{cur, link, c.Value}, a && b && ok && c.Width == 2 && c.Value <= 0xffff && selectCompare(ins[2], Y, c.Out)
}

func (f RoutineFlow) PrioritySelector(root int) (PrioritySelect, bool) {
	// Match the entire side-effect-free decision tree. Keep every original
	// block and branch for alternate entries and failed address guards.
	var p PrioritySelect
	var ok bool
	p.EmptyLeft, p.NonemptyLeft, ok = f.branchAt(root, 4, CondBranch{ZF, 0})
	if !ok {
		return p, false
	}
	p.Left, ok = selectHead(f.Blocks[root].Instructions)
	if !ok {
		return p, false
	}
	p.BothEmpty, p.RightOnly, ok = f.branchAt(p.EmptyLeft, 4, CondBranch{ZF, 0})
	if !ok {
		return p, false
	}
	p.Right, ok = selectHead(f.Blocks[p.EmptyLeft].Instructions)
	if !ok {
		return p, false
	}
	p.CompareKeys, p.LeftOnly, ok = f.branchAt(p.NonemptyLeft, 5, CondBranch{ZF, 1})
	if !ok {
		return p, false
	}
	ins := f.Blocks[p.NonemptyLeft].Instructions
	if len(ins[0]) != 1 || ins[0][0] != (Transfer{Y, A}) {
		return p, false
	}
	other, ok := selectHead(ins[1:])
	if !ok || other != p.Right {
		return p, false
	}
	p.LeftWins, p.RightWins, ok = f.branchAt(p.CompareKeys, 4, CondBranch{C, 0})
	if !ok {
		return p, false
	}
	ins = f.Blocks[p.CompareKeys].Instructions
	if len(ins[0]) != 1 || ins[0][0] != (Transfer{A, X}) {
		return p, false
	}
	p.KeyX, ok = selectLoad(ins[1], Direct, X, A)
	if !ok {
		return p, false
	}
	r, ok := selectRead(ins[2], AbsoluteBank, Y)
	if !ok || !selectCompare(ins[2], A, r.Out) {
		return p, false
	}
	p.KeyY = r.Seg.Offset
	return p, true
}
