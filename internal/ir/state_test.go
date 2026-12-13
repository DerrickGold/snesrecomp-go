package ir

import "testing"

func compareFlow() RoutineFlow {
	f := leafDiamond()
	x, y := Value{1}, Value{2}
	cmp := []Op{ReadReg{A, x}, ConstI{0x55, 1, y}, Alu{Kind: Compare, LHS: x, RHS: y, Width: 1}}
	f.Blocks[0].Instructions = [][]Op{cmp, {CondBranch{Flag: C, TakeIf: 1}}}
	return f
}

func TestStateAcrossArms(t *testing.T) {
	f := compareFlow()
	orig := OperationKey(f.Blocks[0].Instructions[0])
	first := func() StateRewrite { return f.PruneState(nil, false)[0][0] }
	got := first()
	if !got.Changed || !got.Cross || got.Ops[2].(Alu).Omit != ChangedN|ChangedZ {
		t.Fatal(got)
	}
	if OperationKey(f.Blocks[0].Instructions[0]) != orig {
		t.Fatal("mutated input")
	}
	if f.PruneState([]bool{false, true, false, false}, false)[0][0].Changed {
		t.Fatal("crossed hook")
	}
	for _, stop := range [][]Op{
		{Read{Seg: SegRef{Kind: Direct}, Width: 1, Out: Value{9}}},
		{Read{Seg: SegRef{Kind: WorkRAM}, SitePC: 1, Width: 1, Out: Value{9}}},
		{ReadReg{Reg: A, Out: Value{5}}, Write{Seg: SegRef{Kind: WorkRAM}, Width: 1, Src: Value{5}}},
		{PushReg{Reg: A}}, {Call{}}, {RepFlags{0x10}}, {struct{}{}},
	} {
		f = compareFlow()
		f.Blocks[1].Instructions = append([][]Op{stop}, f.Blocks[1].Instructions...)
		if first().Changed {
			t.Fatalf("crossed observer %T", stop[0])
		}
	}
	for _, m := range []func([]FlowBlock){
		func(b []FlowBlock) { b[0].Exit.Edges[0].PC++ },
		func(b []FlowBlock) { b[0].Exit.Edges[1].Target = -1 },
		func(b []FlowBlock) { b[0].Exit.Opaque = true },
		func(b []FlowBlock) { b[1].X = 1 },
	} {
		f = compareFlow()
		m(f.Blocks)
		if first().Changed {
			t.Fatal("crossed unverified transfer")
		}
	}
	f = compareFlow()
	f.Blocks[0].Instructions[1] = []Op{CondBranch{Flag: ZF, TakeIf: 0}}
	if got := first().Ops[2].(Alu).Omit; got != ChangedN {
		t.Fatal(got)
	}
	if got := f.PruneState(nil, true)[0][0]; !got.Rejected || got.Changed {
		t.Fatal("one flag variant should be rejected")
	}
}

func TestStatePackedStatusAndLoops(t *testing.T) {
	f := compareFlow()
	v := Value{1}
	load := []Op{ConstI{42, 1, v}, WriteReg{Reg: X, Width: 1, Src: v}, SetNZ{v, 1}}
	f.Blocks[0].Instructions[0] = load
	// Both arms define the NZ mirrors, but neither replaces packed P.
	if f.PruneState(nil, false)[0][0].Changed {
		t.Fatal("lost P or X input")
	}
	for _, i := range []int{1, 2} {
		f.Blocks[i].Instructions[0] = load
	}
	if got := f.PruneState(nil, false)[0][0]; !got.Cross || len(got.Ops) != 0 {
		t.Fatal(got)
	}
	// One arm loops through a register read before overwriting the value.
	f.Blocks[2].Instructions = [][]Op{{Goto{}}}
	f.Blocks[2].Exit.Edges = []FlowEdge{{Kind: FlowJump, Target: 0, PC: f.Blocks[0].PC}}
	if got := f.PruneState(nil, false)[0][0]; !got.Cross || len(got.Ops) != 0 {
		t.Fatal(got)
	}
	f.Blocks[2].Instructions = [][]Op{{Transfer{Source: X, Destination: A}}, {Goto{}}}
	if got := f.PruneState(nil, false)[0][0]; len(got.Ops) != 2 {
		t.Fatal("lost X at loop input", got)
	}
	// An 8-bit write preserves A's old high byte, even in another block.
	f = compareFlow()
	f.Blocks[0].Instructions[0] = []Op{ConstI{0xbeef, 2, v}, WriteReg{Reg: A, Width: 2, Src: v}}
	for _, i := range []int{1, 2} {
		f.Blocks[i].Instructions[0] = []Op{ConstI{0, 1, v}, WriteReg{Reg: A, Width: 1, Src: v}}
	}
	if f.PruneState(nil, false)[0][0].Changed {
		t.Fatal("lost accumulator high byte")
	}
}

func TestStateJoinAndRollback(t *testing.T) {
	v := Value{1}
	graph := []StateBlock{{Flag: ZF, Next: []int{1, 2}},
		{Body: [][]Op{{ConstI{3, 1, v}, WriteReg{Reg: X, Src: v}}}, Next: []int{3}},
		{Next: []int{3}}, {Body: [][]Op{{IncReg{Reg: Y, Delta: 1}}}}}
	p := PlanRegionState(graph, false)
	if p.Inputs != ChangedX|ChangedY|ChangedZ || p.Commit[3].Before != ChangedX || p.Commit[3].After != ChangedX|ChangedY|ChangedN|ChangedZ {
		t.Fatal(p)
	}
	graph[2].Body = graph[1].Body
	if p = PlanRegionState(graph, false); p.Inputs.Has(X) {
		t.Fatal("redundant load", p)
	}
	if p = PlanRegionState(graph, true); !p.Inputs.Has(X) {
		t.Fatal("alternate entry dropped X", p)
	}
	graph[3].Next = []int{0}
	if p = PlanRegionState(graph, false); !p.Commit[0].Before.Has(Y) || !p.Inputs.Has(X) {
		t.Fatal("back edge", p)
	}
	graph[1].Body = [][]Op{{struct{}{}}}
	if PlanRegionState(graph, false) != nil {
		t.Fatal("unmodeled effect")
	}
	leaf := &LeafGraph{Partial: true, Nodes: []LeafNode{{Branch: &CondBranch{Flag: C}, Next: 1, Taken: LeafFallback}, {Next: LeafReturn}}}
	if leaf.DeferredStack() != 1 {
		t.Fatal("register-only rejection needs no stack image")
	}
	leaf.Nodes[0].Body = [][]Op{{Read{Seg: SegRef{Kind: Direct}, Width: 1, Out: v}}}
	if leaf.DeferredStack() != 0 {
		t.Fatal("return image may alias")
	}
	if (&LeafSummary{Graph: leaf, Memory: WRAMBlock{Reads: 1, Body: 1}}).Cost().Worthwhile() {
		t.Fatal("unpriced speculative restart")
	}
}

func TestStatePairWidthAndPrice(t *testing.T) {
	v, w := Value{1}, Value{2}
	a := []Op{ConstI{0x43, 1, v}, WriteReg{Reg: A, Src: v}}
	b := []Op{ReadReg{A, w}, Write{Seg: SegRef{Kind: Direct}, Width: 1, Src: w}}
	ops, k, _ := StatePair(a, b)
	if k == "" || len(ops) != 3 || ops[2].(Write).Src != v {
		t.Fatal(ops)
	}
	b[1] = Write{Seg: SegRef{Kind: Direct}, Width: 2, Src: w}
	if ops, _, _ := StatePair(a, b); ops != nil {
		t.Fatal("assumed live M")
	}
	if _, ok := scalarEffects(Alu{Kind: Add, Omit: ChangedC}); ok {
		t.Fatal("accepted unsupported ALU mask")
	}
	if (StateCost{Saved: 5, Setup: 4, Extra: 4}).Worthwhile() || !(StateCost{Saved: 6, Setup: 4, Extra: 4}).Worthwhile() {
		t.Fatal("incorrect threshold")
	}
}
