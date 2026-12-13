package ir

import "testing"

func proofFill(limit uint32) RoutineFlow {
	x := X
	v, k := Value{1}, Value{2}
	ret := Return{}
	return RoutineFlow{ComposedScalars: true, Blocks: []FlowBlock{
		{PC: 10, Instructions: [][]Op{{ConstI{Width: 2, Out: v}, WriteReg{Reg: X, Src: v}}}, Exit: FlowExit{Edges: []FlowEdge{{PC: 11, Target: 1}}}},
		{PC: 11, Instructions: [][]Op{
			{ReadReg{Reg: A, Out: v}, Write{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x700, Index: &x}, Width: 2, Src: v}},
			{IncReg{Reg: X, Delta: 2}},
			{ConstI{Width: 2, Value: limit, Out: k}, ReadReg{Reg: X, Out: v}, Alu{Kind: Compare, Width: 2, LHS: v, RHS: k}},
			{CondBranch{Flag: ZF}}}, Exit: FlowExit{Edges: []FlowEdge{{PC: 12, Target: 2}, {PC: 11, Target: 1, Kind: FlowTaken}}}},
		{PC: 12, Instructions: [][]Op{{ret}}, Exit: FlowExit{Frame: CallerFrame, Return: &ret}},
	}}
}

func TestProofBoundedLoop(t *testing.T) {
	f := proofFill(52)
	if f.SummarizeCalls(false) != nil {
		t.Fatal("enabled implicitly")
	}
	s := f.CallProofFlow().SummarizeCalls(false)
	if s == nil || s.Graph.Nodes[1].Repeat != 26 || len(s.Memory.Guards) != 0 || !s.Memory.CheckDB || s.Memory.Writes != 1 {
		t.Fatalf("bounded loop: %+v", s)
	}
	if f.Blocks[0].Instructions[0][1].(WriteReg).Width != 0 {
		t.Fatal("changed source width")
	}
	outer := nestedFixture()
	outer.Blocks[0].Instructions = outer.Blocks[0].Instructions[1:]
	nested := outer.CallProofFlow().ComposeNested(func(uint32, uint8, uint8) *LeafSummary { return s })
	if nested == nil || nested.Graph.Calls != 1 || nested.Graph.Nodes[3].Repeat != 26 {
		t.Fatal("lost nested counted loop")
	}
	for _, end := range []uint32{51, 514, 0} {
		if proofFill(end).CallProofFlow().SummarizeCalls(false) != nil {
			t.Fatal("unreachable or unbounded", end)
		}
	}
	for i, mutate := range []func(*RoutineFlow){
		func(f *RoutineFlow) { f.Entry = 1 },
		func(f *RoutineFlow) { f.Blocks[0].Instructions[0] = []Op{IncReg{Reg: X, Delta: 1}} },
		func(f *RoutineFlow) { f.Blocks[1].Instructions[1] = []Op{IncReg{Reg: Y, Delta: 2}} },
		func(f *RoutineFlow) {
			ins := f.Blocks[1].Instructions[0]
			w := ins[1].(Write)
			w.Seg.Offset = 0xffd0
			ins[1] = w
		},
		func(f *RoutineFlow) { f.Blocks[1].Instructions[2][0] = ConstI{Width: 1, Value: 52, Out: Value{2}} },
	} {
		f := proofFill(52)
		mutate(&f)
		if f.CallProofFlow().SummarizeCalls(false) != nil {
			t.Fatalf("accepted invalid induction or bounds %d", i)
		}
	}
}

func proofModes() RoutineFlow {
	f := nestedFixture()
	start, end := &f.Blocks[1], &f.Blocks[0]
	call := start.Exit.Call
	call.EntryM, call.EntryX = 1, 1
	start.Instructions = [][]Op{{SepFlags{Mask: 0x30}}, {*call}}
	edge := start.Exit.Edges[0]
	edge.M, edge.X, edge.Kind = 1, 1, FlowDispatch
	start.Exit.Edges = append(start.Exit.Edges, edge)
	end.M, end.X = 1, 1
	end.Instructions[0] = []Op{RepFlags{Mask: 0x30}}
	return f
}

func TestProofWidthsAndBarriers(t *testing.T) {
	lookup := func(_ uint32, m, x uint8) *LeafSummary {
		if m != 1 || x != 1 {
			return nil
		}
		return &LeafSummary{M: m, X: x, Body: [][]Op{{IncReg{Reg: A, Delta: 1}}}}
	}
	f := proofModes()
	s := f.CallProofFlow().ComposeNested(lookup)
	if s == nil || !s.Graph.Status || s.StatePlan() == nil || s.Outputs&modeOutputs != modeOutputs || f.ComposeNested(lookup) != nil {
		t.Fatalf("mode transition %+v", s)
	}
	for i, mutate := range []func(*RoutineFlow){
		func(f *RoutineFlow) { f.Blocks[0].Instructions = f.Blocks[0].Instructions[1:] },
		func(f *RoutineFlow) { f.Blocks[1].Instructions[0] = []Op{SepFlags{Mask: 0x38}} },
		func(f *RoutineFlow) { f.Blocks[1].Instructions[0] = []Op{PullReg{}} },
		func(f *RoutineFlow) { f.Blocks[1].Exit.Edges[1].X = 0 },
		func(f *RoutineFlow) { f.Blocks[1].Exit.Edges[1].Target = -1 },
		func(f *RoutineFlow) { f.Blocks[1].Exit.Opaque = true },
	} {
		f := proofModes()
		mutate(&f)
		if f.CallProofFlow().ComposeNested(lookup) != nil {
			t.Fatalf("unproved control or status %d", i)
		}
	}
	if f.CallProofFlow().ComposeNested(func(uint32, uint8, uint8) *LeafSummary { return &LeafSummary{X: 1} }) != nil {
		t.Fatal("borrowed a sibling width")
	}
}

func TestProofMemoryBoundaries(t *testing.T) {
	x := X
	v := Value{1}
	seg := SegRef{Kind: WorkRAM, Offset: 0x8000, Index: &x}
	write := []Op{ReadReg{Reg: A, Out: v}, Write{Seg: seg, Src: v, Width: 2}}
	read := []Op{Read{Seg: seg, Width: 2, Out: v}, WriteReg{Src: v, Reg: Y, Width: 2}}
	pair := [][]Op{write, read}
	if _, n := ForwardPhysical(pair); n != 2 {
		t.Fatal("independent temporaries not renamed")
	}
	if _, n := ForwardWRAM(pair, false); n != 0 {
		t.Fatal("changed default")
	}
	if _, n := ForwardPhysical([][]Op{write, {IncReg{Reg: X, Delta: 2}}, read}); n != 0 {
		t.Fatal("changed index")
	}
	s := &LeafSummary{Graph: &LeafGraph{Nodes: []LeafNode{{Body: pair[:1], Next: 1}, {Body: pair[1:], Next: LeafReturn}}}}
	if len(s.ForwardProofReads().Graph.Nodes[1].Body) != 0 || len(s.Graph.Nodes[1].Body) == 0 {
		t.Fatal("cross-edge scope or mutated graph")
	}
	n := &s.Graph.Nodes[0]
	n.Push = &ReturnImage{}
	if len(s.ForwardProofReads().Graph.Nodes[1].Body) == 0 {
		t.Fatal("forwarded through stack push")
	}
	n.Push = nil
	n.Branch = &CondBranch{Flag: ZF}
	n.Taken = 1
	if len(s.ForwardProofReads().Graph.Nodes[1].Body) == 0 {
		t.Fatal("forwarded through join")
	}
	seg.Offset = 0x10000
	write[1] = Write{Seg: seg, Src: v, Width: 2}
	read[0] = Read{Seg: seg, Width: 2, Out: v}
	if _, n := ForwardPhysical(pair); n != 0 {
		t.Fatal("index may exceed physical WRAM")
	}
	ret := Return{}
	ops := [][]Op{{IncReg{Reg: X, Delta: 1}}, {IncMem{Seg: SegRef{Kind: Direct, Index: &x}, Width: 2, Delta: -1}}, {IncReg{Reg: Y, Delta: 1}}}
	f := RoutineFlow{Blocks: []FlowBlock{{Instructions: append(ops, []Op{ret}), Exit: FlowExit{Return: &ret, Frame: CallerFrame}}}}
	p := f.CallProofFlow().SummarizeCalls(false)
	if p == nil || p.Memory.Writes != 1 || p.Memory.Reads != 1 || len(p.Memory.Guards) != 1 || p.Memory.Guards[0].Delta != 1 {
		t.Fatalf("RMW guard %+v", p)
	}
	plan := PlanProofLocals(ops, false)
	if len(plan[1].Ops) != 1 || !plan[1].Ops[0].RMW || !plan[1].Ops[0].Flush.Has(X) || !plan[2].Ops[0].Load.Has(Y) {
		t.Fatalf("missing observer boundary %+v", plan)
	}
}

func TestProofBitTest(t *testing.T) {
	a, b := Value{1}, Value{2}
	for _, width := range []int{1, 2} {
		ops := []Op{ConstI{Width: width, Out: a, Value: 42}, WriteReg{Src: a, Reg: A, Width: width}, ReadReg{Reg: A, Out: b}, BitTest{Operand: b, Width: width, ZOnly: width == 1}, WriteReg{Reg: A, Width: width, Src: a}}
		if _, ok := BindTemplate(ops); ok {
			t.Fatal("changed default template")
		}
		tmpl, ok := BindProofTemplate(ops)
		if !ok {
			t.Fatal("missing BIT template")
		}
		kept, saved := CollapseComposedRegionState(tmpl.Ops)
		if len(kept) != 4 || saved.Reads != 1 || saved.Writes != 0 || kept[2].(BitTest).Operand != a {
			t.Fatalf("implicit A lost %+v %+v", kept, saved)
		}
	}
}

func TestProofStackBalance(t *testing.T) {
	zero := uint8(0)
	push, pull := PushReg{Reg: X, StaticX: &zero}, PullReg{Reg: X, StaticX: &zero}
	ret := Return{}
	for _, ops := range [][][]Op{
		{{push}, {ret}}, {{pull}, {ret}}, {{push}, {PullReg{Reg: P}}, {ret}}, {{push}, {PullReg{Reg: Y}}, {ret}},
		{{push}, {SepFlags{Mask: 0x10}}, {pull}, {RepFlags{Mask: 0x10}}, {ret}},
	} {
		f := RoutineFlow{Blocks: []FlowBlock{{Instructions: ops, Exit: FlowExit{Frame: CallerFrame, Return: &ret}}}}
		if f.CallProofFlow().SummarizeCalls(false) != nil || f.CallProofFlow().SummarizeLeaf() != nil {
			t.Fatal("accepted ambiguous stack", ops)
		}
	}
	g := LeafGraph{Nodes: []LeafNode{
		{Next: 1, Taken: 2, Branch: &CondBranch{Flag: C}},
		{Body: [][]Op{{push}}, Next: 2},
		{Body: [][]Op{{pull}}, Next: LeafReturn},
	}}
	if g.planCallStack() {
		t.Fatal("inconsistent stack depth at join")
	}
}
