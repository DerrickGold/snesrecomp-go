package ir

import (
	"reflect"
	"testing"
)

func TestNativeRegionLowByteForwarding(t *testing.T) {
	for _, reg := range []Reg{A, X, Y} {
		for _, first := range []int{0, 1, 2} {
			for _, last := range []int{0, 1, 2} {
				for _, use := range []int{1, 2} {
					v, r, o := Value{1}, Value{2}, Value{3}
					ops := []Op{ConstI{0x1c3, 2, v}, WriteReg{reg, v, first}, SetNZ{v, 2}, ReadReg{reg, r}, Shift{LSR, r, use, o}, WriteReg{reg, o, last}, SetNZ{o, use}}
					opt, s := CollapseRegionState(ops)
					fwd := use == 1 || first == 2
					drop := fwd && (reg != A || first == 1 || last == 2 || first == 0 && last == 0)
					if (s.Reads == 1) != fwd || (s.Writes == 1) != drop || s.NZ != 1 || len(opt) != len(ops)-s.Reads-s.Writes-1 {
						t.Fatalf("%s %d,%d,%d: %+v", reg, first, last, use, s)
					}
					for _, op := range opt {
						if shift, ok := op.(Shift); ok && (shift.Src == v) != fwd {
							t.Fatal("wrong source")
						}
					}
					if ops[4].(Shift).Src != r {
						t.Fatal("mutated input")
					}
				}
			}
		}
	}
}
func TestNativeRegionObservers(t *testing.T) {
	for _, fence := range []Op{Read{Width: 1, Out: Value{4}}, Write{Width: 1, Src: Value{1}}, ReadReg{B, Value{4}}, Transfer{A, X}, SetFlag{C, 0}, IncReg{A, 1}, Call{}, ShiftRun{}} {
		ops := []Op{ConstI{5, 2, Value{1}}, WriteReg{A, Value{1}, 2}, SetNZ{Value{1}, 1}, fence, ReadReg{A, Value{2}}, WriteReg{A, Value{2}, 2}, SetNZ{Value{2}, 1}}
		opt, s := CollapseRegionState(ops)
		if s != (RegionSavings{}) || !reflect.DeepEqual(opt, ops) {
			t.Fatalf("optimized over %T: %+v", fence, opt)
		}
	}
}

func TestRegionImplicitReadsAndNZ(t *testing.T) {
	for _, op := range []Op{Transfer{A, X}, Transfer{X, A}, IncReg{A, 1}, ShiftRun{Kind: ASL, Width: 1, Count: 2}} {
		// The implicit read must retain the first write, and the following
		// read has to see the live result. Only the first full NZ is dead.
		seq := []Op{ConstI{5, 2, Value{1}}, WriteReg{A, Value{1}, 2}, SetNZ{Value{1}, 1}, op, ReadReg{A, Value{2}}, WriteReg{A, Value{2}, 2}, SetNZ{Value{2}, 1}}
		got, s := CollapseComposedRegionState(seq)
		if s != (RegionSavings{NZ: 1}) || !reflect.DeepEqual(got, append(append([]Op{}, seq[:2]...), seq[3:]...)) {
			t.Fatalf("%T crossed a register dependency: %+v %+v", op, s, got)
		}
	}
	for _, op := range []Op{IncReg{X, 2}, Transfer{Y, X}, ShiftRun{Kind: LSR, Width: 2, Count: 4}} {
		reg := A
		if _, shift := op.(ShiftRun); shift {
			reg = Y
		}
		seq := []Op{ConstI{9, 2, Value{1}}, WriteReg{reg, Value{1}, 2}, op, ReadReg{reg, Value{2}}, WriteReg{reg, Value{2}, 2}}
		got, s := CollapseComposedRegionState(seq)
		if s != (RegionSavings{Reads: 1, Writes: 1}) || !reflect.DeepEqual(got, []Op{seq[0], op, WriteReg{reg, Value{1}, 2}}) {
			t.Fatalf("%T lost unrelated forwarding: %+v %+v", op, s, got)
		}
	}
}
