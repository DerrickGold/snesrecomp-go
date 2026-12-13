package ir

import "testing"

func TestWholeRunLocalEffects(t *testing.T) {
	const nz = ChangedN | ChangedZ
	v := Value{ID: 1}
	load := []Op{Read{Seg: SegRef{Kind: Direct}, Width: 1, Out: v}, WriteReg{Reg: A, Width: 1, Src: v}, SetNZ{Src: v, Width: 1}}
	store := []Op{ReadReg{Reg: A, Out: v}, Write{Seg: SegRef{Kind: AbsoluteBank}, Width: 2, Src: v}}
	inc := []Op{IncReg{Reg: A, Delta: 1}}
	p := PlanWholeLocals([][]Op{load, inc, store, inc, inc}, true)
	if !p[0].Ops[0].Bus || p[0].Ops[1].Load != ChangedA || p[0].Ops[2].Load != ChangedP || p[1].Ops[0].Load != 0 ||
		p[2].Ops[0].Load != 0 || p[2].Ops[1].Flush != ChangedA|ChangedP|nz || p[2].Commit != 0 ||
		p[3].Ops[0].Load != ChangedA || p[4].Commit != ChangedA|nz {
		t.Fatal(p)
	}
	// A word write fully replaces A. A narrow or live write needs B.
	for width := range 3 {
		w := []Op{ConstI{Out: v, Width: 2}, WriteReg{Reg: A, Width: width, Src: v}}
		p := PlanWholeLocals([][]Op{w, inc}, true)
		if p[0].Ops[1].Load.Has(A) != (width != 2) || p[1].Ops[0].Load != 0 {
			t.Fatal(width, p)
		}
	}
	for _, barrier := range [][]Op{{PushReg{Reg: X}}, {PullReg{Reg: A}}, {RepFlags{Mask: 0x20}}, {SepFlags{Mask: 0x10}},
		{Call{}}, {Return{}}, {Break{}}, {DSP1Projection{}}, {IncMem{Seg: SegRef{Kind: Direct}, Width: 1, Delta: 1}},
		{Read{SitePC: 123, Seg: SegRef{Kind: Direct}, Width: 2, Out: v}}, {ReadReg{Reg: A, Out: v}, Read{Seg: SegRef{Kind: Long}, Width: 1, Out: Value{ID: 2}}},
		{WriteReg{Reg: A, Src: v}}, {Read{Seg: SegRef{Kind: WorkRAM, Offset: 0x1ffff}, Width: 2, Out: v}}} {
		q := PlanWholeLocals([][]Op{inc, inc, barrier, inc, inc}, true)
		if q[1].Commit != ChangedA|nz || len(q[2].Ops) != 0 || q[3].Ops[0].Load != ChangedA {
			t.Fatal(barrier, q)
		}
	}
	// A real bus read must see prior values and may replace even unrelated fields.
	q := PlanWholeLocals([][]Op{inc, inc, load, inc}, false)
	if q[1].Commit != ChangedA|nz || q[2].Ops[1].Load != ChangedA || q[2].Ops[2].Load != ChangedP {
		t.Fatal(q)
	}
	index := X
	load[0] = Read{Seg: SegRef{Kind: WorkRAM, Offset: 0x10000, Index: &index}, Width: 1, Out: v}
	q = PlanWholeLocals([][]Op{inc, inc, load, inc}, false)
	if q[1].Commit != 0 || q[2].Ops[0].Load != ChangedX || q[2].Ops[1].Load != 0 || q[3].Commit != ChangedP|nz|ChangedA {
		t.Fatal(q)
	}
	// The byte at base 0x10000 plus the largest index just fits.
	// A word there could straddle the end. Reject this access even if
	// another pass constructs a WorkRAM operand without ResolveLongWRAM.
	load[0] = Read{Seg: SegRef{Kind: WorkRAM, Offset: 0x10000, Index: &index}, Width: 2, Out: v}
	q = PlanWholeLocals([][]Op{inc, inc, load, inc}, false)
	if q[1].Commit != ChangedA|nz || len(q[2].Ops) != 0 {
		t.Fatal(q)
	}
}

func TestWholeRunLocalArithmetic(t *testing.T) {
	a, b, r := Value{ID: 1}, Value{ID: 2}, Value{ID: 3}
	for _, kind := range []AluKind{Add, Sub} {
		ops := [][]Op{
			{SetFlag{Flag: C, Value: 1}}, {IncReg{Reg: X, Delta: 1}},
			{ReadReg{Reg: X, Out: a}, ConstI{Out: b, Width: 2}, Alu{Kind: kind, Width: 2, LHS: a, RHS: b, Out: &r}, WriteReg{Reg: A, Src: r, Width: 2}},
			{ReadReg{Reg: A, Out: a}, Shift{Kind: ROR, Width: 2, Src: a, Out: r}, WriteReg{Reg: A, Src: r, Width: 2}},
		}
		p := PlanWholeLocals(ops, true)
		alu := p[2].Ops[2]
		if !alu.SharedALU || alu.Flush != ChangedC || alu.Load != 0 || p[3].Ops[1].Load != ChangedC || p[3].Commit.Has(V) || !p[3].Commit.Has(P) || !p[3].Commit.Has(X) {
			t.Fatal(p)
		}
		p = PlanWholeLocals(ops, false)
		if p[2].Ops[2].SharedALU || p[2].Ops[2].Flush != 0 || p[3].Ops[1].Load != 0 || !p[3].Commit.Has(V) {
			t.Fatal(p)
		}
	}
}
