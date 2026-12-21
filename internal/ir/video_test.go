package ir

import "testing"

type unknownVideoOp struct{}

func testVideoLoad(seg SegRef) []Op {
	v := Value{1}
	return []Op{Read{Seg: seg, Out: v, Width: 1}, WriteReg{Reg: A, Src: v}, SetNZ{Src: v, Width: 1}}
}

func TestBeamPoll(t *testing.T) {
	h := SegRef{Kind: AbsoluteBank, Offset: 0x4212}
	lda := testVideoLoad(h)
	bit := []Op{lda[0], BitTest{Operand: Value{1}, Width: 1}}
	branch := []Op{CondBranch{Flag: ZF, TakeIf: 1}}
	out := Value{4}
	mask := []Op{ConstI{Value: 0x40, Width: 1, Out: Value{2}}, ReadReg{Reg: A, Out: Value{3}},
		Alu{Kind: And, LHS: Value{3}, RHS: Value{2}, Out: &out, Width: 1}, WriteReg{Reg: A, Src: out}}
	fused, kind := FuseSemantic(lda, mask)
	if kind == "" {
		t.Fatal("missing fused case")
	}
	for _, code := range [][][]Op{
		{bit, branch}, {bit, {CondBranch{Flag: V}}}, {lda, branch},
		{lda, mask, branch}, {fused, branch},
		{lda, {mask[0], BitTest{Operand: Value{2}, Width: 1, ZOnly: true}}, branch},
	} {
		if !BeamPoll(code) {
			t.Errorf("rejected idempotent loop %+v", code)
		}
	}
	x := X
	for _, code := range [][][]Op{
		{lda, {CondBranch{Flag: V}}}, {lda[:2], branch},
		{{Read{Seg: h, Width: 2, Out: Value{1}}, bit[1]}, branch},
		{{bit[0], BitTest{Operand: Value{2}, Width: 1}}, branch},
		{testVideoLoad(SegRef{Kind: AbsoluteBank, Offset: 0x4212, Index: &x}), branch},
		{testVideoLoad(SegRef{Kind: AbsoluteBank, Offset: 0x4210}), branch},
		{lda, {IncReg{Reg: X, Delta: 1}}, branch}, {lda, bit, branch}, {lda, {unknownVideoOp{}}, branch},
		{{bit[0], bit[1], WriteReg{Reg: X, Src: Value{1}}}, branch},
		{lda, {mask[0], mask[1], mask[2], WriteReg{Reg: X, Src: out}}, branch},
		{{fused[0], fused[1], fused[2], Alu{Kind: And, LHS: Value{2}, RHS: Value{1}, Width: 1, Out: &out}, fused[4]}, branch},
	} {
		if BeamPoll(code) {
			t.Errorf("accepted unsafe poll %+v", code)
		}
	}
}

func TestBeamCarryProof(t *testing.T) {
	load := testVideoLoad(SegRef{Kind: AbsoluteBank, Offset: 0x4212})
	branch := []Op{CondBranch{Flag: C, TakeIf: 1}}
	a, b := Value{2}, Value{3}
	op := Shift{Kind: LSR, Width: 1, Src: a, Out: b}
	src, dst := ReadReg{Reg: A, Out: a}, WriteReg{Reg: A, Src: b, Width: 1}
	if !BeamPoll([][]Op{load, {src, op, dst}, branch}) {
		t.Fatal("missed LDA/LSR/BCS")
	}
	for _, shift := range [][]Op{
		{src, op, WriteReg{Reg: X, Src: b}}, {src, op, WriteReg{Reg: A, Src: a}},
		{src, Shift{Kind: ROR, Width: 1, Src: a, Out: b}, dst},
		{src, Shift{Kind: LSR, Width: 2, Src: a, Out: b}, dst},
		{src, Shift{Kind: LSR, Width: 1, Src: b, Out: a}, dst},
	} {
		if BeamPoll([][]Op{load, shift, branch}) {
			t.Errorf("unsafe test %+v", shift)
		}
	}
}

func TestPPUWrites(t *testing.T) {
	x, y := X, Y
	store := func(reg uint32, zero bool) []Op {
		v := Value{2}
		var src Op = ReadReg{Reg: A, Out: v}
		if zero {
			src = ConstI{Out: v, Width: 1}
		}
		return []Op{src, Write{Seg: SegRef{Kind: AbsoluteBank, Offset: reg}, Width: 1, Src: v}}
	}
	load := func(i uint32) []Op { return testVideoLoad(SegRef{Kind: Direct, Offset: i, Index: &x}) }
	code := [][]Op{load(1)[:2], store(0x210d, false), load(2), store(0x210d, false), store(0x210e, true),
		load(4), store(0x2132, false), load(5), store(0x2132, false), {Call{}}}
	p, ok := PlanPPUWrites(code)
	if !ok || p.Count != 9 || !p.Direct || p.Index != X || len(p.Writes) != 5 ||
		!p.Writes[2].Zero || p.Writes[4] != (PPUWrite{Offset: 5, Port: 0x32}) {
		t.Fatalf("bad transfer plan %+v", p)
	}
	for _, tc := range []struct {
		at   int
		repl []Op
	}{
		{7, load(5)[:2]}, {7, load(256)}, {7, testVideoLoad(SegRef{Kind: Direct, Index: &y})},
		{7, testVideoLoad(SegRef{Kind: AbsoluteBank, Index: &x})}, {7, []Op{Stop{}}}, {4, []Op{unknownVideoOp{}}},
		{8, store(0x2100, false)}, {8, store(0x2140, false)}, {8, store(0x4300, false)},
		{8, store(0x2133, true)}, {8, []Op{ReadReg{Reg: X, Out: Value{2}}, code[8][1]}},
		{8, []Op{ReadReg{Reg: A, Out: Value{8}}, code[8][1]}}, {4, []Op{IncReg{Reg: X, Delta: 1}}},
		{7, []Op{Read{Width: 2, Seg: SegRef{Kind: Direct, Index: &x}, Out: Value{1}}, code[7][1], code[7][2]}},
	} {
		bad := append([][]Op(nil), code...)
		bad[tc.at] = tc.repl
		if plan, ok := PlanPPUWrites(bad); ok {
			t.Errorf("accepted unsafe step %d %+v: %+v", tc.at, tc.repl, plan)
		}
	}
}
