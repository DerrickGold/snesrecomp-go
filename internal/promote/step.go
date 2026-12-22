package promote

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// values names what one instruction's temporaries hold.
type values struct {
	num map[int]num
	reg map[int]ir.Reg
}

func newValues() *values { return &values{map[int]num{}, map[int]ir.Reg{}} }

func (v *values) of(id ir.Value, width int) num {
	n, ok := v.num[id.ID]
	if !ok || n.Max > mask(width) {
		return below(width)
	}
	return n
}

func (f *facts) reg(r ir.Reg, m uint8) *num {
	if r == ir.A {
		if m != 0 {
			return &f.lo
		}
		return &f.a
	}
	return f.index(r)
}

// step applies one operation and returns the widths after it. Control
// transfers and their effects on the facts belong to the caller.
func (f *facts) step(raw ir.Op, v *values, m, x uint8, pb uint32) (uint8, uint8) {
	regWidth := func(r ir.Reg) int { return ir.RegisterWidth(r, m, x) }
	_, def, _ := effects(raw, m, x)
	if def&(sNZ|sC) != 0 {
		f.forget()
	}
	if _, step := raw.(ir.IncReg); !step {
		f.objects &^= def
	}
	switch op := raw.(type) {
	case ir.ConstI:
		v.num[op.Out.ID] = exactly(op.Value & mask(op.Width))
	case ir.Read:
		v.num[op.Out.ID] = below(op.Width)
	case ir.Write, ir.IncMem, ir.BitSetMem, ir.BitClearMem:
		if seg, _, ok := operand(raw); !f.traced || !ok || seg.Kind == ir.Stack {
			f.pushed = nil
		}
	case ir.ReadReg:
		if op.Reg == ir.A || op.Reg == ir.X || op.Reg == ir.Y {
			v.num[op.Out.ID], v.reg[op.Out.ID] = *f.reg(op.Reg, m), op.Reg
		}
	case ir.WriteReg:
		if w, ok := ir.WriteFacts(op.Reg, op.Width, m, x); ok && ir.IsGeneralRegister(op.Reg) {
			f.assign(w, v.of(op.Src, w.Width), m)
		}
	case ir.Alu:
		lhs, rhs := v.of(op.LHS, op.Width), v.of(op.RHS, op.Width)
		if op.Kind == ir.Compare {
			if r, ok := v.reg[op.LHS.ID]; ok && rhs.Known() && op.Width == regWidth(r) {
				f.flags = ir.CompareSource(r, op.Width, rhs.Min)
			}
		} else {
			v.num[op.Out.ID] = ir.ArithmeticBounds(op.Kind, op.Width, lhs, rhs, f.carry, f.decimal)
		}
		if fx, ok := ir.ALUFacts(op.Kind); !ok || fx.Flags.Has(ir.C) {
			f.carry = -1
		}
	case ir.Shift:
		v.num[op.Out.ID] = ir.ShiftBounds(op.Kind, op.Width, 1, v.of(op.Src, op.Width))
		f.carry = -1
	case ir.IncReg:
		r, width := f.reg(op.Reg, m), regWidth(op.Reg)
		f.flags = ir.StepSource(op, width, *r)
		*r = r.Add(op.Delta, width)
	case ir.SetFlag:
		switch op.Flag {
		case ir.C:
			f.carry = int8(op.Value)
		case ir.DF:
			f.decimal = op.Value != 0
		}
	case ir.RepFlags, ir.SepFlags:
		f.forget()
		change, _ := ir.StatusFacts(op)
		if change.Mask&1 != 0 {
			f.carry = int8(change.Apply(0) & 1)
		}
		if change.Mask&8 != 0 {
			f.decimal = change.Set
		}
		nextM, nextX := change.Widths(m, x)
		f.setM(m, nextM)
		if change.NarrowsIndex() {
			f.narrowIndexes()
		}
		m, x = nextM, nextX
	case ir.ExchangeAccumulatorBytes:
		f.lo, f.hi = f.hi, f.lo
		f.a = below(2)
	case ir.PushReg:
		s, _ := ir.StackEffect(op, m, x)
		v := below(s.Width)
		switch op.Reg {
		case ir.A, ir.X, ir.Y:
			v = *f.reg(op.Reg, m)
		case ir.DB:
			if f.db.kind == baseConst {
				v = exactly(f.db.c)
			}
		case ir.PB:
			v = exactly(pb)
		case ir.D:
			v = f.word(ir.D, m)
		}
		f.push(v, s.Width)
	case ir.PullReg:
		s, _ := ir.StackEffect(op, m, x)
		n := f.pull(s.Width)
		switch op.Reg {
		case ir.A, ir.X, ir.Y:
			if w, ok := ir.WriteFacts(op.Reg, s.Width, m, x); ok {
				f.assign(w, n, m)
			}
		case ir.DB:
			f.db, f.entryDB = base{}, false
			if n.Known() {
				f.db = base{baseConst, n.Min}
			}
		case ir.D:
			f.d, f.entryD, f.restored = base{}, false, !n.Known()
			if n.Known() {
				f.d = base{baseConst, n.Min}
			}
		case ir.P:
			f.carry, f.decimal = -1, false
		}
	case ir.PushEffectiveAddress:
		s, _ := ir.StackEffect(op, m, x)
		v := below(s.Width)
		if op.Seg.Kind == ir.AbsoluteBank {
			v = exactly(op.Seg.Offset & 0xffff)
		}
		f.push(v, s.Width)
	case ir.Transfer:
		f.transfer(op, m, x)
	case ir.BlockMove:
		f.a, f.lo, f.hi = exactly(0xffff), exactly(0xff), exactly(0xff)
		f.x, f.y = below(regWidth(ir.X)), below(regWidth(ir.Y))
		f.db, f.entryDB, f.pushed = base{baseConst, uint32(op.DestinationBank)}, false, nil
		f.forget()
	}
	return m, x
}

func (f *facts) transfer(op ir.Transfer, m, x uint8) {
	t, ok := ir.TransferFacts(op, m, x)
	if !ok {
		return // effects rejects it, so no block with one is ever run
	}
	src := f.word(op.Source, m)
	switch op.Destination {
	case ir.A, ir.X, ir.Y:
		f.assign(t.RegisterWrite, src, m)
		if op.Destination != ir.A {
			f.flags = ir.ResultSource(op.Destination, t.Width)
		}
	case ir.D:
		f.d, f.entryD, f.restored = base{}, false, false
		if src.Known() {
			f.d = base{baseConst, src.Min}
		} else if src.Max <= directLimit && src.Even() {
			f.d = base{kind: baseLow}
		}
	case ir.S:
		f.pushed = nil
		if f.free && !src.Known() {
			f.free, f.depth, f.home = false, f.home, 0
			return
		}
		if !f.free {
			f.home = f.depth
		}
		f.free, f.depth = true, 0
	}
}

// returnsHome tells what to make of a new value of S. A buffer's address is a
// constant in the code. Whatever else replaces that address was saved before,
// and nearly always it is the routine's own frame. One comparison confirms it.
func (f facts) returnsHome(op ir.Transfer, m, x uint8) bool {
	was := f.free
	f.transfer(op, m, x)
	return was && !f.free
}

// refine narrows the tested register along one side of a branch.
func (f *facts) refine(flag ir.Reg, set bool, m, x uint8) {
	s := f.flags
	if s.Reg == "" || s.Width != ir.RegisterWidth(s.Reg, m, x) {
		return
	}
	r := f.reg(s.Reg, m)
	*r = s.Refine(*r, flag, set)
}
