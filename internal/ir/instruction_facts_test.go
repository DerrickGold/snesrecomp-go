package ir

import (
	"math/rand"
	"slices"
	"testing"
)

func TestInstructionFactsDependencies(t *testing.T) {
	a, b, c := Value{0}, Value{1}, Value{2}
	k := ConstI{Width: 2, Out: a}
	reg := ReadReg{Reg: A, Out: b}
	cmp := Alu{Kind: Compare, LHS: b, RHS: a, Width: 2}
	for _, ins := range [][]Op{{k, reg, cmp}, {reg, k, cmp}} {
		f, ok := CompareFacts(ins)
		if !ok || !f.Immediate || f.Literal != k || f.Reg != reg {
			t.Fatal(ins)
		}
	}
	cmp.LHS, cmp.RHS = a, b
	if _, ok := CompareFacts([]Op{k, reg, cmp}); ok {
		t.Fatal("commuted a subtraction")
	}
	op := Alu{Kind: And, LHS: b, RHS: a, Width: 2, Out: &c}
	w := WriteReg{Reg: A, Src: c}
	nz := SetNZ{Src: c, Width: 2}
	ins := []Op{k, reg, op, w, nz}
	if f, ok := ImmediateFacts(ins); !ok || !f.NZ {
		t.Fatal(ins)
	}
	for _, bad := range [][]Op{
		{k, reg, op, w, SetNZ{Src: b, Width: 2}},
		{k, reg, op, w, SetNZ{Src: c, Width: 1}},
		{k, reg, op, WriteReg{Reg: X, Src: c}},
		{k, reg, op, w, nz, Write{}},
		{k, reg, Alu{Kind: And, LHS: b, RHS: a, Width: 2, Out: &b}, WriteReg{Reg: A, Src: b}},
	} {
		if _, ok := ImmediateFacts(bad); ok {
			t.Fatal(bad)
		}
	}
	if _, ok := StoreFacts([]Op{k, Write{Src: a, Width: 1}}); ok {
		t.Fatal("truncated store")
	}
	if _, ok := LoadFacts([]Op{k, w, nz}); ok {
		t.Fatal("unbound register write")
	}
}

func TestPollFactsCheckWordBoundary(t *testing.T) {
	v := Value{2}
	r := Read{Width: 2, Out: v, Seg: SegRef{Kind: AbsoluteBank, Offset: 0x2142}}
	branch := []Op{CondBranch{Flag: ZF}}
	poll := func() bool {
		p, ok := PollFacts([]Op{r, WriteReg{Reg: A, Src: v}, SetNZ{Src: v, Width: 2}}, branch)
		return ok && p.APU()
	}
	if !poll() {
		t.Fatal("last port pair")
	}
	r.Seg.Offset++
	if poll() {
		t.Fatal("read crosses last port")
	}
	r.Seg.Offset--
	r.SitePC = 1
	if poll() {
		t.Fatal("site-specific read")
	}
}

func TestStateInvalidationMatchesRebuild(t *testing.T) {
	rng := rand.New(rand.NewSource(117))
	mask := func() ContinuationState { return ContinuationState(rng.Intn(256)) }
	for _, seed := range []ContinuationState{0, stateAll} {
		for range 60 {
			v := make([]StateVertex, 16)
			for i := range v {
				v[i] = StateVertex{Use: mask(), Def: mask(), In: seed}
				for range rng.Intn(4) {
					v[i].Next = append(v[i].Next, rng.Intn(len(v)))
				}
			}
			solver := NewStateSolver(v)
			for range 16 {
				j := rng.Intn(len(v))
				v[j].Use, v[j].Def, v[j].Observe = mask(), mask(), mask()
				full := slices.Clone(v)
				for i := range full {
					full[i].In, full[i].Out = seed, 0
				}
				SolveState(full)
				solver.Invalidate([]int{j, j}, seed)
				for i := range v {
					if full[i].In != v[i].In || full[i].Out != v[i].Out {
						t.Fatalf("stale block %d after editing %d", i, j)
					}
				}
			}
		}
	}
}
