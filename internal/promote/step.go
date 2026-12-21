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

func sum(a, b num, carry int8, width int) num {
	m := mask(width)
	r := num{Max: m}
	if carry < 0 {
		if a.Max+b.Max+1 <= m {
			r.Min, r.Max = a.Min+b.Min, a.Max+b.Max+1
		}
		return r
	}
	r.Bits = min(a.Bits, b.Bits)
	r.Rem = (a.Rem + b.Rem + uint32(carry)) & (1<<r.Bits - 1)
	if a.Max+b.Max+uint32(carry) <= m {
		r.Min, r.Max = a.Min+b.Min+uint32(carry), a.Max+b.Max+uint32(carry)
	}
	return r
}

// step applies one operation and returns the widths after it. Control
// transfers and their effects on the facts belong to the caller.
func (f *facts) step(raw ir.Op, v *values, m, x uint8, pb uint32) (uint8, uint8) {
	wa, wx := 2-int(m), 2-int(x)
	regWidth := func(r ir.Reg) int {
		if r == ir.A {
			return wa
		}
		return wx
	}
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
		w := regWidth(op.Reg)
		*f.reg(op.Reg, m) = v.of(op.Src, w)
	case ir.Alu:
		lhs, rhs := v.of(op.LHS, op.Width), v.of(op.RHS, op.Width)
		switch op.Kind {
		case ir.Compare:
			if r, ok := v.reg[op.LHS.ID]; ok && rhs.Known() && op.Width == regWidth(r) {
				f.test, f.bound, f.compare = r, rhs.Min, true
			}
			f.carry = -1
		case ir.Add:
			v.num[op.Out.ID] = sum(lhs, rhs, f.carry, op.Width)
			if f.decimal {
				v.num[op.Out.ID] = below(op.Width)
			}
			f.carry = -1
		case ir.Sub:
			out := below(op.Width)
			if f.carry >= 0 && rhs.Known() && !f.decimal {
				out = lhs.Add(-int(rhs.Min)-1+int(f.carry), op.Width)
			}
			v.num[op.Out.ID] = out
			f.carry = -1
		case ir.And:
			switch {
			case rhs.Known():
				v.num[op.Out.ID] = lhs.And(rhs.Min)
			default:
				v.num[op.Out.ID] = num{Max: min(lhs.Max, rhs.Max)}
			}
		default:
			v.num[op.Out.ID] = below(op.Width)
		}
	case ir.Shift:
		src := v.of(op.Src, op.Width)
		switch op.Kind {
		case ir.ASL:
			v.num[op.Out.ID] = src.Shl(op.Width)
		case ir.LSR:
			v.num[op.Out.ID] = src.Shr()
		default:
			v.num[op.Out.ID] = below(op.Width)
		}
		f.carry = -1
	case ir.IncReg:
		r := f.reg(op.Reg, m)
		f.test, f.bound = op.Reg, 0
		f.dec, f.decFrom = op.Delta == -1, *r
		*r = r.Add(op.Delta, regWidth(op.Reg))
	case ir.SetFlag:
		switch op.Flag {
		case ir.C:
			f.carry = int8(op.Value)
		case ir.DF:
			f.decimal = op.Value != 0
		}
	case ir.RepFlags:
		f.forget()
		if op.Mask&0x01 != 0 {
			f.carry = 0
		}
		f.decimal = f.decimal && op.Mask&0x08 == 0
		if op.Mask&0x20 != 0 {
			f.setM(m, 0)
			m = 0
		}
		if op.Mask&0x10 != 0 {
			x = 0
		}
	case ir.SepFlags:
		f.forget()
		if op.Mask&0x01 != 0 {
			f.carry = 1
		}
		f.decimal = f.decimal || op.Mask&0x08 != 0
		if op.Mask&0x20 != 0 {
			f.setM(m, 1)
			m = 1
		}
		if op.Mask&0x10 != 0 {
			f.narrowIndexes()
			x = 1
		}
	case ir.ExchangeAccumulatorBytes:
		f.lo, f.hi = f.hi, f.lo
		f.a = below(2)
	case ir.PushReg:
		switch op.Reg {
		case ir.A, ir.X, ir.Y:
			f.push(*f.reg(op.Reg, m), regWidth(op.Reg))
		case ir.DB:
			v := below(1)
			if f.db.kind == baseConst {
				v = exactly(f.db.c)
			}
			f.push(v, 1)
		case ir.PB:
			f.push(exactly(pb), 1)
		case ir.D:
			v := below(2)
			if f.d.kind == baseConst {
				v = exactly(f.d.c)
			}
			f.push(v, 2)
		default:
			f.push(below(1), 1)
		}
	case ir.PullReg:
		switch op.Reg {
		case ir.A, ir.X, ir.Y:
			w := regWidth(op.Reg)
			*f.reg(op.Reg, m) = f.pull(w)
		case ir.DB:
			f.db, f.entryDB = base{}, false
			if n := f.pull(1); n.Known() {
				f.db = base{baseConst, n.Min}
			}
		case ir.D:
			f.d, f.entryD, f.restored = base{}, false, false
			if n := f.pull(2); n.Known() {
				f.d = base{baseConst, n.Min}
			} else {
				f.restored = true
			}
		case ir.P:
			f.pull(1)
			f.carry, f.decimal = -1, false
		}
	case ir.PushEffectiveAddress:
		if op.Seg.Kind == ir.AbsoluteBank {
			f.push(exactly(op.Seg.Offset&0xffff), 2)
		} else {
			f.push(below(2), 2)
		}
	case ir.Transfer:
		f.transfer(op, m, x)
	case ir.BlockMove:
		f.a, f.lo, f.hi = exactly(0xffff), exactly(0xff), exactly(0xff)
		f.x, f.y = below(wx), below(wx)
		f.db, f.entryDB, f.pushed = base{baseConst, uint32(op.DestinationBank)}, false, nil
		f.forget()
	}
	return m, x
}

func (f *facts) transfer(op ir.Transfer, m, x uint8) {
	full := f.a
	if m != 0 {
		full = num{Max: 0xffff, Rem: f.lo.Rem, Bits: f.lo.Bits}
		if f.lo.Known() && f.hi.Known() {
			full = exactly(f.hi.Min<<8 | f.lo.Min)
		}
	}
	var src num
	switch op.Source {
	case ir.A:
		src = full
	case ir.X, ir.Y:
		src = *f.index(op.Source)
	case ir.D:
		src = below(2)
		if f.d.kind == baseConst {
			src = exactly(f.d.c)
		}
	default:
		src = below(2)
	}
	switch op.Destination {
	case ir.X, ir.Y:
		if x != 0 {
			src = src.Low()
		}
		*f.index(op.Destination) = src
		f.test, f.bound = op.Destination, 0
	case ir.A:
		switch {
		case m == 0:
			f.a = src
		case op.Source == ir.D || op.Source == ir.S:
			f.lo, f.hi = src.Low(), below(1)
			if src.Known() {
				f.hi = exactly(src.Min >> 8)
			}
		default:
			f.lo = src.Low()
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
func (f *facts) refine(flag ir.Reg, value int, m, x uint8) {
	if f.test == "" {
		return
	}
	r := f.reg(f.test, m)
	limit := uint32(0xffff)
	if f.test == ir.A && m != 0 || f.test != ir.A && x != 0 {
		limit = 0xff
	}
	switch {
	case flag == ir.C && f.compare && value == 1:
		*r = r.Clamp(f.bound, limit)
	case flag == ir.C && f.compare && f.bound > 0:
		*r = r.Clamp(0, f.bound-1)
	case flag == ir.ZF && value == 1:
		*r = exactly(f.bound)
	case flag == ir.ZF:
		if r.Max == f.bound && f.bound > 0 {
			*r = r.Clamp(0, f.bound-1)
		}
		if r.Min == f.bound {
			*r = r.Clamp(f.bound+1, limit)
		}
	case flag == ir.N && f.dec && value == 0 && f.decFrom.Max > 0 && f.decFrom.Max <= limit/2+1:
		// A wrapped decrement would have been negative.
		*r = r.Clamp(0, f.decFrom.Max-1)
	}
}
