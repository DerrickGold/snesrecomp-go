package ir

import "testing"

func nestedFixture() RoutineFlow {
	pc, target := uint32(0x818034), uint32(0x818111)
	call := Call{Target: &target, SourcePC: &pc}
	ret := Return{}
	x := X
	return RoutineFlow{Entry: 1, Blocks: []FlowBlock{
		{PC: pc + 3, Instructions: [][]Op{{Read{Seg: SegRef{Kind: Direct, Index: &x}, Width: 1, Out: Value{1}}, WriteReg{Reg: A, Width: 1, Src: Value{1}}}, {ret}}, Exit: FlowExit{Frame: CallerFrame, Return: &ret}},
		{PC: pc, Instructions: [][]Op{{call}}, Exit: FlowExit{Frame: CalleeFrame, Call: &call, Edges: []FlowEdge{{Kind: FlowResume, Target: 0, PC: pc + 3}}}},
	}}
}

func TestNestedCompleteOnly(t *testing.T) {
	child := &LeafSummary{Body: [][]Op{{IncReg{Reg: X, Delta: 1}}}}
	lookup := func(pc uint32, m, x uint8) *LeafSummary {
		if pc != 0x818111 || m|x != 0 {
			return nil
		}
		return child
	}
	f := nestedFixture()
	s := f.ComposeNested(lookup)
	if s == nil || s.Graph.Calls != 1 || s.Graph.Depth != 1 || s.Graph.ExtraBytes != 2 || s.Graph.Nodes[0].Push.Word != 0x8036 ||
		s.Graph.Nodes[2].Next != 1 || len(s.Memory.Guards) != 1 || s.Memory.Guards[0].Delta != 1 || s.StatePlan() == nil {
		t.Fatalf("bad nested proof %+v", s)
	}
	if f.Blocks[1].Exit.Call == nil {
		t.Fatal("changed original flow")
	}
	for _, mutate := range []func(*FlowBlock){
		func(b *FlowBlock) { b.Exit.Opaque = true },
		func(b *FlowBlock) { b.Exit.Edges[0].PC++ },
		func(b *FlowBlock) { b.Exit.Edges[0].M = 1 },
		func(b *FlowBlock) { b.Exit.Edges[0].Kind = FlowDispatch },
		func(b *FlowBlock) { b.Exit.Frame = NoFrame },
		func(b *FlowBlock) { b.Exit.Edges = append(b.Exit.Edges, b.Exit.Edges[0]) },
	} {
		bad := nestedFixture()
		mutate(&bad.Blocks[1])
		if bad.ComposeNested(lookup) != nil {
			t.Fatal("accepted an ambiguous return")
		}
	}
	for _, child = range []*LeafSummary{nil, {Long: true}, {X: 1}, {Graph: &LeafGraph{Partial: true}}, {Body: [][]Op{{Transfer{Source: A, Destination: X}}}}} {
		if f.ComposeNested(lookup) != nil {
			t.Fatal("unsafe or unproved callee")
		}
	}
}

func countFixture() RoutineFlow {
	x := X
	return RoutineFlow{Blocks: []FlowBlock{
		{PC: 10, Instructions: [][]Op{{IncMem{Seg: SegRef{Kind: Direct, Index: &x}, Width: 1, Delta: 1}}}, Exit: FlowExit{Edges: []FlowEdge{{Kind: FlowNext, Target: 1, PC: 11}}}},
		{PC: 11, Instructions: [][]Op{{IncReg{Reg: X, Delta: -2}}, {CondBranch{Flag: ZF, TakeIf: 0}}}, Exit: FlowExit{Edges: []FlowEdge{{Kind: FlowNext, Target: 2, PC: 12}, {Kind: FlowTaken, Target: 0, PC: 10}}}},
		{PC: 12},
	}}
}

func TestCountedLoopProof(t *testing.T) {
	f := countFixture()
	p := f.CountedLoopAt(0)
	if p == nil || p.Stride[X] != -2 || p.Memory.Reads != 1 || p.Memory.Writes != 1 || p.Exit != 2 || !p.State.Inputs.Has(X) || !p.State.Commit[0].After.Has(X) {
		t.Fatalf("bad induction: %+v", p)
	}
	for _, mutate := range []func([]FlowBlock){
		func(b []FlowBlock) {
			b[0].Instructions[0] = []Op{IncMem{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x2100}, Width: 1, Delta: 1}}
		},
		func(b []FlowBlock) { b[0].Instructions[0] = []Op{Read{Seg: SegRef{Kind: Direct}, Width: 1, SitePC: 1}} },
		func(b []FlowBlock) { b[0].Instructions = append(b[0].Instructions, []Op{IncReg{Reg: X, Delta: 1}}) },
		func(b []FlowBlock) { b[1].Instructions[0] = []Op{IncReg{Reg: X, Delta: -3}} },
		func(b []FlowBlock) { b[1].Instructions[1] = []Op{CondBranch{Flag: C}} },
		func(b []FlowBlock) { b[1].Exit.Edges[0] = FlowEdge{Target: 1, PC: 11} },
		func(b []FlowBlock) { b[1].Exit.Edges[1].X = 1 },
		func(b []FlowBlock) { b[0].Exit.Opaque = true },
		func(b []FlowBlock) {
			b[1].Instructions[0] = []Op{IncReg{Reg: Y, Delta: -2}}
			b[0].Instructions = append(b[0].Instructions, []Op{Transfer{Source: A, Destination: X}})
		},
	} {
		bad := countFixture()
		mutate(bad.Blocks)
		if bad.CountedLoopAt(0) != nil {
			t.Fatal("unsafe induction")
		}
	}
}

func TestChainPrivateLanding(t *testing.T) {
	f := leafDiamond()
	path := []PackedPath{{Nodes: []int{0, 1, 2}, Exit: 3}}
	protected := make([]bool, 4)
	if got := f.PrivateLinks(path, protected); len(got) != 1 || got[0] != 3 {
		t.Fatal(got)
	}
	if got := f.PrivateLinks(nil, protected); len(got) != 0 {
		t.Fatal("lost alternate landing", got)
	}
	protected[3] = true
	if len(f.PrivateLinks(path, protected)) != 0 {
		t.Fatal("consumed protected label")
	}
	f.Blocks = append(f.Blocks, FlowBlock{Exit: FlowExit{Edges: []FlowEdge{{Target: 3, Kind: FlowDispatch}}}})
	if len(f.PrivateLinks(path, make([]bool, 5))) != 0 {
		t.Fatal("lost runtime entry")
	}
	g := countFixture()
	g.Blocks[1].Exit.Edges[1].Target = 1
	if len(g.PrivateLinks(nil, make([]bool, 3))) != 0 {
		t.Fatal("lost self edge")
	}
}

func TestNestedKnownWidthResume(t *testing.T) {
	f := nestedFixture()
	resume := f.Blocks[1].Exit.Edges[0]
	resume.Kind = FlowDispatch
	resume.M = 1
	resume.Target = 2
	f.Blocks = append(f.Blocks, FlowBlock{PC: resume.PC, M: 1, Exit: FlowExit{Opaque: true}})
	f.Blocks[1].Exit.Edges = append(f.Blocks[1].Exit.Edges, resume)
	lookup := func(uint32, uint8, uint8) *LeafSummary { return &LeafSummary{} }
	if f.ComposeNested(lookup) == nil {
		t.Fatal("lost exact M/X resume")
	}
	f.Blocks[1].Exit.Edges[1].PC++
	if f.ComposeNested(lookup) != nil {
		t.Fatal("accepted alternate resume PC")
	}
	f.Blocks[1].Exit.Edges[1] = resume
	f.Blocks[0].Exit = FlowExit{Edges: []FlowEdge{{Kind: FlowNext, Target: 2, PC: resume.PC, M: 1}}}
	f.Blocks[0].Instructions = f.Blocks[0].Instructions[:1]
	if f.ComposeNested(lookup) != nil {
		t.Fatal("escaped kept graph")
	}
}
