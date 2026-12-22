package ir

import (
	"reflect"
	"testing"
)

// concreteUse executes one consumer on a register file and returns all it
// can publish. Bytes that it drops must not appear in the result.
func concreteUse(raw Op, v uint16) (out [2]uint16) {
	mask := func(width int) uint16 {
		if width == 1 {
			return 0xff
		}
		return 0xffff
	}
	const other = 0x35a7
	switch op := raw.(type) {
	case Alu:
		m := mask(op.Width)
		out[0] = (v&m + other&m) & m
		if uint32(v&m)+uint32(other&m) > uint32(m) {
			out[1] = 1 // carry
		}
	case Shift:
		m := mask(op.Width)
		out[0], out[1] = v&m>>1, v&1
	case BitTest:
		if v&other&mask(op.Width) == 0 {
			out[0] = 1
		}
	case SetNZ:
		m := mask(op.Width)
		out[0] = v & m & (m>>1 + 1)
		if v&m == 0 {
			out[1] = 1
		}
	case Write:
		out[0] = v & mask(op.Width)
	case Push:
		out[0] = v & mask(op.Width)
	case WriteReg:
		w, _ := WriteFacts(op.Reg, op.Width, 0, 0) // the wider mode
		out[0] = v & mask(w.Width)
	}
	return out
}

func TestValueUsesConcrete(t *testing.T) {
	v := Value{ID: 1}
	for _, tc := range []struct {
		op   Op
		want int
	}{
		{Alu{Kind: Add, LHS: v, RHS: Value{ID: 2}, Width: 1}, 1},
		{Alu{Kind: Add, LHS: v, RHS: Value{ID: 2}, Width: 2}, 2},
		{Shift{Kind: LSR, Src: v, Width: 1}, 1},
		{Shift{Kind: LSR, Src: v, Width: 2}, 2},
		{BitTest{Operand: v, Width: 1}, 1},
		{BitTest{Operand: v, Width: 2}, 2},
		{SetNZ{Src: v, Width: 1}, 1},
		{SetNZ{Src: v, Width: 2}, 2},
		{Write{Src: v, Width: 1}, 1},
		{Write{Src: v, Width: 2}, 2},
		{Push{Src: v, Width: 1}, 1},
		{Push{Src: v, Width: 2}, 2},
		{WriteReg{Reg: A, Src: v, Width: 1}, 1},
		{WriteReg{Reg: X, Src: v, Width: 2}, 2},
		{WriteReg{Reg: A, Src: v}, 0},
		{WriteReg{Reg: Y, Src: v}, 0},
		{WriteReg{Reg: D, Src: v}, 2},
		{WriteReg{Reg: DB, Src: v}, 1},
	} {
		uses, ok := ValueUses(tc.op)
		if !ok || uses[0] != (ValueUse{v, tc.want}) {
			t.Fatalf("%#v: %+v", tc.op, uses)
		}
		high := false
		for n := range 1 << 16 {
			if concreteUse(tc.op, uint16(n)) != concreteUse(tc.op, uint16(n)&0xff) {
				high = true
				break
			}
		}
		if high != (tc.want != 1) {
			t.Errorf("%#v: high byte used %t", tc.op, high)
		}
	}
}

// Every field that names a consumed temporary must be listed.
func TestValueUsesComplete(t *testing.T) {
	out := Value{ID: 90}
	for _, op := range []Op{
		Alu{Kind: And, LHS: Value{ID: 1}, RHS: Value{ID: 2}, Width: 1, Out: &out}, Shift{Src: Value{ID: 1}, Width: 2, Out: out},
		BitTest{Operand: Value{ID: 1}, Width: 1}, SetNZ{Src: Value{ID: 1}, Width: 1}, Write{Src: Value{ID: 1}, Width: 1},
		WriteReg{Reg: A, Src: Value{ID: 1}}, Push{Src: Value{ID: 1}, Width: 1},
		Read{Out: out}, DSP1ProjectionRead{Read: Read{Out: out}}, ConstI{Out: out}, ReadParameter{Out: out}, ReadReg{Reg: A, Out: out}, Pull{Out: out},
		IncReg{}, ShiftRun{}, Transfer{}, ExchangeAccumulatorBytes{}, PushReg{}, PullReg{}, IncMem{}, BitSetMem{}, BitClearMem{},
		BlockMove{}, PushEffectiveAddress{}, SetFlag{}, RepFlags{}, SepFlags{}, ExchangeCarryEmulation{}, CondBranch{}, Goto{},
		IndirectGoto{}, Call{}, Return{}, Break{}, Stop{}, Nop{},
	} {
		var want []Value
		s := reflect.ValueOf(op)
		for i := range s.NumField() {
			if v, ok := s.Field(i).Interface().(Value); ok && s.Type().Field(i).Name != "Out" {
				want = append(want, v)
			}
		}
		uses, ok := ValueUses(op)
		var got []Value
		for _, u := range uses {
			got = append(got, u.Value)
		}
		if !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("%T: got %v, want %v", op, got, want)
		}
	}
	for _, op := range []Op{nil, struct{}{}, DSP1Projection{}} {
		if _, ok := ValueUses(op); ok {
			t.Errorf("accepted %T", op)
		}
	}
	for _, width := range []int{-1, 0, 3} {
		for _, op := range []Op{SetNZ{Width: width}, WriteReg{Reg: A, Width: width}} {
			if uses, ok := ValueUses(op); !ok || uses[0].Width != 0 {
				t.Errorf("%#v: %+v", op, uses)
			}
		}
	}
}
