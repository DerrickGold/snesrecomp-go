package ir

import "testing"

func leafDiamond() RoutineFlow {
	x := X
	r := Return{}
	f := RoutineFlow{ComposedScalars: true, Blocks: make([]FlowBlock, 4)}
	for i := range f.Blocks {
		f.Blocks[i].PC = 0x808000 + uint32(i)
	}
	edge := func(k EdgeKind, i int) FlowEdge { return FlowEdge{Kind: k, Target: i, PC: f.Blocks[i].PC} }
	b := f.Blocks
	b[0].Instructions = [][]Op{{CondBranch{Flag: C, TakeIf: 1}}}
	b[0].Exit.Edges = []FlowEdge{edge(FlowNext, 1), edge(FlowTaken, 2)}
	b[1].Instructions = [][]Op{{IncReg{Reg: X, Delta: 2}}, {Goto{}}}
	b[1].Exit.Edges = []FlowEdge{edge(FlowJump, 3)}
	b[2].Instructions = [][]Op{{IncReg{Reg: X, Delta: -1}}}
	b[2].Exit.Edges = []FlowEdge{edge(FlowNext, 3)}
	b[3].Instructions = [][]Op{{Read{Seg: SegRef{Kind: Direct, Index: &x}, Width: 2, Out: Value{1}}, WriteReg{Reg: A, Width: 2, Src: Value{1}}}, {r}}
	b[3].Exit = FlowExit{Return: &r, Frame: CallerFrame}
	return f
}

func TestLeafGraphProof(t *testing.T) {
	f := leafDiamond()
	s := f.SummarizeCalls(false)
	if s == nil || s.Graph == nil || s.Graph.Partial || s.Graph.Paths != 2 || s.Memory.Body != 3 ||
		s.Inputs != ChangedC|ChangedX || s.Outputs != ChangedX|ChangedA|ChangedN|ChangedZ ||
		len(s.Memory.Guards) != 2 || s.Memory.Guards[0].Delta != 2 || s.Memory.Guards[1].Delta != -1 {
		t.Fatalf("lost path effects: %+v", s)
	}
	if f.SummarizeLeaf() != nil {
		t.Fatal("changed single-block policy")
	}
	for _, mutate := range []func([]FlowBlock){
		func(b []FlowBlock) { b[0].Exit.Edges[1].PC++ },
		func(b []FlowBlock) { b[0].Exit.Edges[1].Kind = FlowDispatch },
		func(b []FlowBlock) { b[0].Exit.Edges[0].Target = -1 },
		func(b []FlowBlock) { b[0].Instructions[0][0] = CondBranch{Flag: DF} },
		func(b []FlowBlock) { b[1].Exit.Edges[0] = FlowEdge{Kind: FlowJump, Target: 0, PC: b[0].PC} },
		func(b []FlowBlock) { b[2].Instructions[0] = []Op{Transfer{Source: A, Destination: X}} },
		func(b []FlowBlock) { b[2].Instructions[0] = []Op{struct{}{}} },
		func(b []FlowBlock) { b[2].M = 1; b[0].Exit.Edges[1].M = 1 },
		func(b []FlowBlock) { b[2].Exit.Opaque = true },
		func(b []FlowBlock) { b[2].Exit.Call = &Call{} },
		func(b []FlowBlock) { b[3].Exit.Return.OwnFrameWord = true },
		func(b []FlowBlock) { b[3].Exit.Return.Interrupt = true },
		func(b []FlowBlock) {
			b[3].Instructions[0][0] = Read{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x1fff}, Width: 2, Out: Value{1}}
		},
		func(b []FlowBlock) {
			b[3].Instructions[0][0] = Read{Seg: SegRef{Kind: Direct}, SitePC: 1, Width: 2, Out: Value{1}}
		},
		func(b []FlowBlock) { b[2].Instructions = make([][]Op, 21) },
	} {
		bad := leafDiamond()
		mutate(bad.Blocks)
		if bad.SummarizeCalls(true) != nil {
			t.Fatalf("unsafe graph: %+v", bad.Blocks)
		}
	}
}

func TestLeafGraphPartial(t *testing.T) {
	f := leafDiamond()
	b := f.Blocks
	b[2].Exit = FlowExit{Call: &Call{}, Frame: CalleeFrame}
	b[2].Instructions = [][]Op{{Call{}}}
	if f.SummarizeCalls(false) != nil {
		t.Fatal("entered a callee")
	}
	s := f.SummarizeCalls(true)
	if s == nil || !s.Graph.Partial || len(s.Graph.Nodes) != 3 || s.Graph.Nodes[0].Taken != LeafFallback {
		t.Fatalf("missing side exit %+v", s)
	}
	store := []Op{ReadReg{Reg: A, Out: Value{2}}, Write{Seg: SegRef{Kind: Direct}, Width: 1, Src: Value{2}}}
	b[1].Instructions = append([][]Op{store}, b[1].Instructions...)
	if f.SummarizeCalls(true) == nil {
		t.Fatal("store on committed arm")
	}
	b[0].Instructions = append([][]Op{store}, b[0].Instructions...)
	if f.SummarizeCalls(true) != nil {
		t.Fatal("restart after a store")
	}
}

func TestLeafGraphScalarPolicy(t *testing.T) {
	f := leafDiamond()
	b := f.Blocks
	b[1].Instructions[0] = []Op{ShiftRun{Kind: LSR, Width: 1, Count: 3}}
	if f.SummarizeCalls(false) == nil {
		t.Fatal("composed shift rejected")
	}
	f.ComposedScalars = false
	if f.SummarizeCalls(false) != nil {
		t.Fatal("unexpected legacy shift selection")
	}
	f.ComposedScalars = true
	b[1].Instructions[0] = []Op{ShiftRun{Kind: ROR, Width: 1, Count: 3}}
	if f.SummarizeCalls(false) != nil {
		t.Fatal("malformed shift run accepted")
	}
}

func TestLeafGraphRestartAfterRejoin(t *testing.T) {
	// One incoming path has already stored. Even a safe return on the
	// other path cannot make the shared downstream fallback restartable.
	f := leafDiamond()
	b := f.Blocks
	b[1].Instructions[0] = []Op{ReadReg{Reg: A, Out: Value{3}}, Write{Seg: SegRef{Kind: Direct}, Width: 1, Src: Value{3}}}
	r := Return{}
	b[3].Instructions[1] = []Op{CondBranch{Flag: ZF, TakeIf: 0}}
	b[3].Exit = FlowExit{Edges: []FlowEdge{{Kind: FlowNext, PC: 11, Target: 4}, {Kind: FlowTaken, PC: 12, Target: 5}}}
	f.Blocks = append(b, FlowBlock{PC: 11, Instructions: [][]Op{{r}}, Exit: FlowExit{Return: &r, Frame: CallerFrame}},
		FlowBlock{PC: 12, Instructions: [][]Op{{Stop{Wait: true}}}, Exit: FlowExit{Opaque: true}})
	if s := f.SummarizeCalls(true); s != nil {
		t.Fatalf("replayed a store across a join: %+v", s)
	}
	f.Blocks[1].Instructions[0] = []Op{IncReg{Reg: X, Delta: 1}}
	if s := f.SummarizeCalls(true); s == nil || s.Graph.Paths != 2 || !s.Graph.Partial {
		t.Fatal("lost rejoined paths")
	}
}
