package ir

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

func TestArithmeticBoundsByteDomain(t *testing.T) {
	for i := uint32(0); i < 256; i++ {
		a := value.Exactly(i)
		for j := uint32(0); j < 256; j++ {
			b := value.Exactly(j)
			for _, carry := range []int8{0, 1} {
				for _, kind := range []AluKind{Add, Sub} {
					v := i + j + uint32(carry)
					if kind == Sub {
						v = i - j - 1 + uint32(carry)
					}
					for _, c := range []int8{carry, -1} {
						got := ArithmeticBounds(kind, 1, a, b, c, false)
						if !got.Contains(v & 255) {
							t.Fatalf("%v %x %x carry %d with fact %d -> %+v", kind, i, j, carry, c, got)
						}
					}
				}
			}
			if !CompareBounds(value.Below(1), 1, j, C, i >= j).Contains(i) || !CompareBounds(value.Below(1), 1, j, ZF, i == j).Contains(i) {
				t.Fatalf("compare %x with %x", i, j)
			}
		}
		for n := 1; n <= 8; n++ {
			if !ShiftBounds(ASL, 1, n, a).Contains(i<<n&255) || !ShiftBounds(LSR, 1, n, a).Contains(i>>n) {
				t.Fatalf("shift %x by %d", i, n)
			}
		}
	}
}

func TestArithmeticBoundsConservative(t *testing.T) {
	a, b := value.Bounds{Min: 0xff00, Max: 0xffff}, value.Exactly(0x100)
	if r := ArithmeticBounds(Add, 2, a, b, 0, false); r.Min != 0 || r.Max != 0xff {
		t.Fatalf("same wrap %+v", r)
	}
	if r := ArithmeticBounds(Add, 2, a, b, -1, false); r.Max != 0x100 {
		t.Fatalf("unknown carry %+v", r)
	}
	if r := ArithmeticBounds(Add, 2, a, value.Exactly(1), 0, false); r.Min != 0 || r.Max != 65535 {
		t.Fatalf("split interval %+v", r)
	}
	for _, kind := range []AluKind{Add, Sub} {
		if r := ArithmeticBounds(kind, 2, a, b, 0, true); r != value.Below(2) {
			t.Fatalf("assumed binary mode %+v", r)
		}
	}
	if ShiftBounds(ROL, 2, 1, b) != value.Below(2) {
		t.Fatal("ignored incoming carry")
	}
}

func TestStoredValueJoinsOnlyThroughRegister(t *testing.T) {
	a, b := Value{1}, Value{9}
	r := Read{Seg: SegRef{Kind: Direct}, Out: a, Width: 1}
	w := Write{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x4302}, Src: b, Width: 1}
	load := []Op{r, WriteReg{Reg: X, Src: a}, SetNZ{Src: a, Width: 1}}
	store := []Op{ReadReg{Reg: X, Out: b}, w}
	split, ok := StoredValueFacts([][]Op{load, store})
	if !ok || !split.Loaded || !split.Load.NZ || split.Count != 2 || split.Reg != X {
		t.Fatal(split)
	}
	if _, ok := StoredValueFacts([][]Op{append(load, w)}); ok {
		t.Fatal("fused store uses a foreign value")
	}
	w.Src = a
	if _, ok := StoredValueFacts([][]Op{load, {ReadReg{Reg: A, Out: a}, w}}); ok {
		t.Fatal("same SSA number crossed instruction boundary")
	}
	fused, ok := StoredValueFacts([][]Op{append(load, w)})
	if !ok || fused.Count != 1 || fused.Load != split.Load {
		t.Fatal(fused)
	}
	w.Width = 2
	if _, ok := StoredValueFacts([][]Op{append(load, w)}); ok {
		t.Fatal("widened store")
	}
}

func TestSpeculativeBodyRequiresReversibleEffects(t *testing.T) {
	f := RoutineFlow{}
	a, b, c := Value{1}, Value{2}, Value{3}
	bus := SegRef{Kind: Direct}
	body := [][]Op{{Read{Seg: bus, Width: 2, Out: a}, ReadReg{Reg: A, Out: b}, Alu{Kind: Add, Width: 2, LHS: b, RHS: a, Out: &c}, Write{Seg: bus, Width: 2, Src: c}}}
	if e, ok := f.speculativeBody(body); !ok || !e.Binary || e.Reads != 1 || e.Stores != 1 {
		t.Fatal(e)
	}
	for _, op := range []Op{IncMem{Seg: bus, Width: 2, Delta: 1}, PullReg{Reg: P}, Write{Seg: bus, Width: 2, Src: c}, struct{}{}} {
		if _, ok := f.speculativeBody(append(body, []Op{op})); ok {
			t.Fatalf("accepted %T", op)
		}
	}
}

func TestStackAndStatusScope(t *testing.T) {
	for _, op := range []Op{PushReg{Reg: PB}, PullReg{Reg: D}, PullReg{Reg: P}} {
		if _, ok := StackFacts([]Op{op}); !ok {
			t.Fatal(op)
		}
		if _, ok := CallStackOp([]Op{op}); ok {
			t.Fatal("interrupt-only access admitted to scalar frame")
		}
	}
	for _, op := range []Op{PullReg{Reg: PB}, PushReg{Reg: X}, PullReg{Reg: A}} {
		if _, ok := StackFacts([]Op{op}); ok {
			t.Fatal(op)
		}
	}
	for mask := 0; mask < 256; mask++ {
		for _, op := range []Op{RepFlags{Mask: byte(mask)}, SepFlags{Mask: byte(mask)}} {
			f, ok := StatusFacts(op)
			if !ok {
				t.Fatal(op)
			}
			for p := 0; p < 256; p++ {
				expected := byte(p &^ mask)
				if _, set := op.(SepFlags); set {
					expected = byte(p | mask)
				}
				m, x := f.Widths(byte(p>>5&1), byte(p>>4&1))
				if f.Apply(byte(p)) != expected || m != expected>>5&1 || x != expected>>4&1 {
					t.Fatalf("%v on %x", op, p)
				}
			}
		}
	}
}

func TestPreserveWholeIntervalWrap(t *testing.T) {
	for _, tc := range []struct {
		name   string
		got    value.Bounds
		lo, hi uint32
	}{
		{"borrow", ArithmeticBounds(Sub, 2, value.Bounds{Min: 0, Max: 2}, value.Exactly(3), 1, false), 0xfffd, 0xffff},
		{"shift", ShiftBounds(ASL, 2, 1, value.Bounds{Min: 0x8000, Max: 0x8002}), 0, 4},
		{"word increment", value.Bounds{Min: 65534, Max: 65535}.Add(3, 2), 1, 2},
		{"byte decrement", value.Bounds{Min: 0, Max: 3}.Add(-4, 1), 252, 255},
		{"split wrap", value.Bounds{Min: 0, Max: 3}.Add(-3, 1), 0, 255},
	} {
		if tc.got.Min != tc.lo || tc.got.Max != tc.hi {
			t.Errorf("%s gave %+v", tc.name, tc.got)
		}
	}
}
