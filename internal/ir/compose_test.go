package ir

import (
	"reflect"
	"testing"
)

func composeShift(n int, kind ShiftKind, width, write int) []Op {
	a, v := Value{2*n + 1}, Value{2*n + 2}
	return []Op{ReadReg{A, a}, Shift{kind, a, width, v}, WriteReg{A, v, write}}
}

func stepOps(steps []TunedInstruction) [][]Op {
	out := make([][]Op, len(steps))
	for i, step := range steps {
		out[i] = step.Ops
	}
	return out
}

func TestCompositionUsesTransformedNeighbors(t *testing.T) {
	for _, kind := range []ShiftKind{LSR, ASL} {
		for w := 1; w <= 2; w++ {
			for write := 0; write <= 2; write++ {
				var raw [][]Op
				for i := 0; i < 8; i++ {
					raw = append(raw, composeShift(i, kind, w, write))
				}
				for cut := 1; cut < 8; cut++ {
					parts := append(stepOps(TuneBlock(raw[:cut])), stepOps(TuneBlock(raw[cut:]))...)
					want := []TunedInstruction{{0, []Op{ShiftRun{kind, w, write, 8}}}}
					got := TuneBlock(parts)
					if combined, ok := FuseRegisterRun(parts); !ok || combined != want[0].Ops[0] {
						t.Fatalf("native macro matcher rejected split %d: %v", cut, parts)
					}
					if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(TuneBlock(stepOps(got)), want) {
						t.Fatalf("split %d, %v became %v", cut, parts, got)
					}
				}
				over := TuneBlock(append(raw, composeShift(8, kind, w, write)))
				if len(over) != 2 || over[1].First != 8 {
					t.Fatal("shift exceeded the emitter limit")
				}
			}
		}
	}
	// The first pair exceeds the bound. After the second pair combines,
	// the new neighbor can combine with the previously rejected prefix.
	got := TuneBlock([][]Op{{IncReg{X, 8}}, {IncReg{X, 1}}, {IncReg{X, -1}}})
	if !reflect.DeepEqual(got, []TunedInstruction{{0, []Op{IncReg{X, 8}}}}) {
		t.Fatalf("missed new neighbor: %v", got)
	}
	if got := TuneBlock([][]Op{{IncReg{Y, 4}}, {IncReg{Y, -4}}}); !reflect.DeepEqual(got, []TunedInstruction{{0, []Op{IncReg{Y, 0}}}}) {
		t.Fatalf("lost cancelling pair's final flags: %v", got)
	}
}

func TestCompositionPreservesProofsAndInput(t *testing.T) {
	v := Value{1}
	x := X
	raw := [][]Op{
		{RepFlags{0x20}}, {SepFlags{0x10}},
		{ConstI{0x100, 2, v}, WriteReg{A, v, 0}},
		{IncReg{Y, 2}}, {IncReg{Y, 1}},
		{Transfer{A, D}},
		{ShiftRun{LSR, 2, 0, 4}}, composeShift(4, LSR, 2, 0),
		{Read{Seg: SegRef{Kind: Direct, Offset: 0x20, Index: &x}, Width: 2, Out: Value{11}}, WriteReg{A, Value{11}, 0}},
		{WriteReg{Y, Value{12}, 2}},
	}
	before := make([]string, len(raw))
	for i, q := range raw {
		before[i] = OperationKey(q)
	}
	got := TuneBlock(raw)
	ops := stepOps(got)
	if len(got) != 8 || got[5].First != 6 || ops[5][0] != (ShiftRun{LSR, 2, 2, 5}) || ops[6][0].(Read).Seg.Kind != WorkRAM ||
		ops[6][0].(Read).Seg.Offset != 0x120 || ops[6][1].(WriteReg).Width != 2 || ops[7][0].(WriteReg).Width != 2 {
		t.Fatalf("lost width, D or X range: %#v", got)
	}
	if !reflect.DeepEqual(stepOps(TuneBlock(ops)), ops) {
		t.Fatal("unstable register facts on a second pass")
	}
	for i, q := range raw {
		if OperationKey(q) != before[i] {
			t.Fatalf("changed input %d", i)
		}
	}
	for _, op := range []Op{IncReg{A, -1}, ShiftRun{ASL, 2, 2, 3}, Transfer{Y, A}} {
		a := TuneBlock([][]Op{raw[0], raw[1], raw[2], {op}, raw[5], raw[8]})
		if a[5].Ops[0].(Read).Seg.Kind == WorkRAM {
			t.Fatalf("stale A after %T", op)
		}
	}
}

func TestCompositionHonorsBothRepresentationsOfNZ(t *testing.T) {
	nz := SetNZ{Value{1}, 1}
	for _, op := range []Op{IncReg{A, 3}, IncReg{X, 0}, ShiftRun{ASL, 2, 0, 4}, Shift{LSR, Value{1}, 1, Value{2}}, Alu{Kind: Compare, LHS: Value{1}, RHS: Value{2}, Width: 2}} {
		first := []Op{ConstI{5, 1, Value{1}}, nz}
		for _, full := range []bool{true, false} {
			seq := [][]Op{first, {op}}
			if full {
				seq = append(seq, []Op{ConstI{6, 1, Value{2}}, SetNZ{Value{2}, 1}})
			}
			got := TuneBlock(seq)
			if (len(got[0].Ops) == 1) != full || len(got[1].Ops) != 1 || !reflect.DeepEqual(got[1].Ops[0], op) {
				t.Fatalf("mirror writer %T, full=%v: %v", op, full, got)
			}
		}
	}
	empty := TuneBlock([][]Op{{nz}, {Transfer{A, X}}})
	if len(empty) != 2 || empty[0].Ops != nil || !reflect.DeepEqual(TuneBlock(stepOps(empty)), empty) {
		t.Fatalf("lost or unstable empty instruction: %v", empty)
	}
	got := TuneBlock([][]Op{{ConstI{5, 1, Value{1}}, nz}, {Transfer{A, X}}})
	if len(got[0].Ops) != 1 || got[1].Ops[0] != (Transfer{A, X}) {
		t.Fatalf("failed full status overwrite: %v", got)
	}
}

func TestCompositionStopsAtObserversAndIncompatibleInputs(t *testing.T) {
	for _, barrier := range []Op{Call{}, CondBranch{ZF, 1}, PullReg{Reg: P}, ExchangeCarryEmulation{}, Read{SitePC: 0x128000, Width: 1}, Write{Seg: SegRef{Kind: WorkRAM}}, DSP1Projection{}, DSP1ProjectionRead{}, ReadReg{P, Value{3}}, ShiftRun{}, struct{}{}} {
		a := []Op{ConstI{5, 1, Value{1}}, SetNZ{Value{1}, 1}}
		next := []Op{WriteReg{A, Value{2}, 0}, SetNZ{Value{2}, 1}}
		result := TuneBlock([][]Op{{RepFlags{0x30}}, a, {barrier}, next})
		if len(result) != 4 || len(result[1].Ops) != 2 {
			t.Fatalf("lost flags at %T", barrier)
		}
		if _, read := barrier.(ReadReg); !read && result[3].Ops[0].(WriteReg).Width != 0 {
			t.Fatalf("kept unproven width after %T", barrier)
		}
		in := [][]Op{{IncReg{X, 1}}, {barrier}, {IncReg{X, 1}}}
		if len(TuneBlock(in)) != 3 {
			t.Fatalf("crossed %T", barrier)
		}
	}
	for _, op := range []Op{ShiftRun{ASL, 1, 0, 3}, ShiftRun{LSR, 2, 0, 2}, ShiftRun{LSR, 1, 1, 3}, ShiftRun{LSR, 1, 0, 9}, ShiftRun{ROR, 1, 0, 2}} {
		if _, ok := composeRegisters([]Op{ShiftRun{LSR, 1, 0, 2}}, []Op{op}); ok {
			t.Fatalf("accepted %+v", op)
		}
	}
}
