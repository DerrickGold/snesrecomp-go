package promote

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// A ready poll followed by four word reads into two interleaved arrays.
// The chip, mapped ports, count and destination spans are runtime facts.
type rasterLoop struct{ status, data, ab, cd uint32 }

func absoluteWord(s ir.SegRef, indexed bool) bool {
	return s.Kind == ir.AbsoluteBank && s.Bank == nil && s.AddressParameter == nil &&
		s.Offset < 0xffff && ((s.Index == nil && !indexed) || (indexed && s.Index != nil && *s.Index == ir.X))
}

func rasterShape(poll, body *Block) (r rasterLoop, ok bool) {
	for _, b := range []*Block{poll, body} {
		if b.M != 0 || b.X != 0 || b.Barrier != "" || b.Yields || b.Table != nil {
			return
		}
		for _, ins := range b.Code {
			if ins.M != 0 || ins.X != 0 || ins.Sets != 0 {
				return
			}
		}
	}
	if len(poll.Code) != 2 || len(body.Code) != 14 {
		return
	}
	test := poll.Code[0].Ops
	if len(test) != 2 {
		return
	}
	sr, valid := test[0].(ir.Read)
	if !valid || sr.Width != 2 || !absoluteWord(sr.Seg, false) || test[1] != (ir.BitTest{Width: 2, Operand: sr.Out}) {
		return
	}
	r.status = sr.Seg.Offset
	single := func(ins Instr, op ir.Op) bool { return len(ins.Ops) == 1 && ins.Ops[0] == op }
	if !single(poll.Code[1], ir.CondBranch{Flag: ir.N}) || !single(body.Code[13], ir.CondBranch{Flag: ir.ZF}) ||
		!single(body.Code[12], ir.IncReg{Reg: ir.Y, Delta: -1}) {
		return
	}
	var dst [4]uint32
	for k := range dst {
		read, write := body.Code[2*k].Ops, body.Code[2*k+1].Ops
		if len(read) != 3 || len(write) != 2 || !single(body.Code[8+k], ir.IncReg{Reg: ir.X, Delta: 1}) {
			return
		}
		load, valid := ir.LoadFacts(read)
		src := load.Read
		if !valid || load.Immediate || !load.NZ || src.Width != 2 || !absoluteWord(src.Seg, false) || load.Destination.Reg != ir.A || load.Destination.Width != 0 {
			return
		}
		if k != 0 && src.Seg.Offset != r.data {
			return
		}
		r.data = src.Seg.Offset
		out, valid := ir.StoreFacts(write)
		store := out.Write
		if !valid || out.Immediate || out.Source.Reg != ir.A || store.Width != 2 || !absoluteWord(store.Seg, true) {
			return
		}
		dst[k] = store.Seg.Offset
	}
	r.ab, r.cd = dst[0], dst[2]
	return r, dst[1] == r.ab+2 && dst[3] == r.cd+2 && r.ab <= 0x1ffc && r.cd <= 0x1ffc &&
		r.status != r.data && r.data >= 0x6000 && r.status >= 0x6000
}

func (w *writer) raster(i int) {
	p := &w.Blocks[i]
	if w.checking || len(p.Next) != 2 || p.Next[1].Target != i || p.Next[0].Target < 0 {
		return
	}
	j := p.Next[0].Target
	b := &w.Blocks[j]
	if len(b.Next) != 2 || b.Next[1].Target != i || b.Next[0].Target < 0 {
		return
	}
	r, ok := rasterShape(p, b)
	if !ok {
		return
	}
	for _, k := range []int{i, j} {
		if w.stop[k] != "" || w.host[k] != hostNever || w.calls[k].kind != callNone || w.leaves[k] != leaveNone {
			return
		}
		for _, e := range w.Blocks[k].Next {
			if e.Long || e.M != 0 || e.X != 0 || w.waits(k, e) || w.mismatched(k, e.Target) {
				return
			}
		}
	}
	// Both blocks preserve DB, the stack, widths and C. The final BIT
	// sees $8080 (V clear) and the final DEY leaves zero in Y and NZ.
	w.usesDB = true
	w.line("#if SNESRECOMP_FAST_BUS_DSP1_WORDS")
	w.line("{")
	w.line("const int last = sr_promoted_raster(cpu, (db << 16) | 0x%xu, (db << 16) | 0x%xu, x + 0x%xu, x + 0x%xu, y);", r.status, r.data, r.ab, r.cd)
	w.line("if (last >= 0) {")
	w.line("a = (uint32)last; x += 4u * y; y = nv = zv = vv = 0;")
	w.line("goto B%d;", b.Next[0].Target)
	w.line("}")
	w.line("}")
	w.line("#endif")
	w.goes[i] = append(w.goes[i], b.Next[0].Target)
}
