package ir

import (
	"slices"
	"testing"
)

func threadedReturnFixture() RoutineFlow {
	f := threadedPrefixFixture()
	b := &f.Blocks[3]
	ret := Return{SourcePC: &b.PC}
	b.Instructions = [][]Op{{ret}}
	b.Exit = FlowExit{Return: &ret, Frame: CallerFrame}
	return f
}

func TestThreadedReturnPlan(t *testing.T) {
	f := threadedReturnFixture()
	// Both tests reach the same RTS. The second continues on the taken
	// edge to an indexed transfer, outside the speculative path.
	e := f.Blocks[1].Exit.Edges
	e[0], e[1] = e[1], e[0]
	e[0].Kind, e[1].Kind = FlowNext, FlowTaken
	p := f.ThreadedReturn()
	if p == nil || p.Key != (HandlerKey{Address: f.Blocks[0].PC}) || len(p.Nodes) != 2 ||
		!slices.Equal(p.RTS, []uint32{f.Blocks[3].PC, f.Blocks[3].PC}) || !slices.Equal(p.Take, []int{1, 0}) {
		t.Fatalf("lost short return or branch orientation %+v", p)
	}
	a, b := p.Nodes[0], p.Nodes[1]
	if a.Preflight || a.Memory.Reads != 2 || !slices.Equal(a.Next, []int{1, 3}) ||
		!b.Preflight || !b.Memory.Binary || b.Memory.Writes != 2 || !slices.Equal(b.Next, []int{3, 2}) {
		t.Fatalf("lost guards or original labels %+v", p)
	}
	if f.Blocks[1].Exit.Edges[0].Target != 3 || len(f.Blocks[1].Instructions) != 6 {
		t.Fatal("changed original continuation")
	}
}

func TestThreadedReturnSingleTest(t *testing.T) {
	for mode := range uint8(4) {
		m, x := mode>>1, mode&1
		f := decisionFixture(m, x)
		f.Entry = 1
		b := &f.Blocks[3]
		ret := Return{SourcePC: &b.PC}
		b.Instructions = [][]Op{{ret}}
		b.Exit = FlowExit{Return: &ret, Frame: CallerFrame}
		p := f.ThreadedReturn()
		if p == nil || p.Key != (HandlerKey{f.Blocks[1].PC, m, x}) || len(p.Nodes) != 1 ||
			p.Take[0] != 1 || p.RTS[0] != b.PC || !slices.Equal(p.Nodes[0].Next, []int{2, 3}) {
			t.Fatalf("M%dX%d: %+v", m, x, p)
		}
	}
}

func TestThreadedReturnBoundaries(t *testing.T) {
	for i, mutate := range []func(*RoutineFlow){
		func(f *RoutineFlow) { f.Entry = -1 },
		func(f *RoutineFlow) { f.callProofs = true },
		func(f *RoutineFlow) { f.Blocks[0].Exit.Opaque = true },
		func(f *RoutineFlow) { f.Blocks[0].Exit.Edges[1].Target = -1 },
		func(f *RoutineFlow) { f.Blocks[3].X = 1 },
		func(f *RoutineFlow) { f.Blocks[3].Exit.Frame = NoFrame },
		func(f *RoutineFlow) { f.Blocks[3].Exit.Opaque = true },
		func(f *RoutineFlow) { f.Blocks[3].Exit.Indexed = &HandlerKey{} },
		func(f *RoutineFlow) { f.Blocks[3].Exit.Call = &Call{} },
		func(f *RoutineFlow) { f.Blocks[3].Exit.Edges = []FlowEdge{{Target: 0}} },
		func(f *RoutineFlow) { f.Blocks[3].Exit.Return = nil },
		func(f *RoutineFlow) { f.Blocks[3].Exit.Return.Long = true },
		func(f *RoutineFlow) { f.Blocks[3].Exit.Return.Interrupt = true },
		func(f *RoutineFlow) { f.Blocks[3].Exit.Return.OwnFrameWord = true },
		func(f *RoutineFlow) { f.Blocks[3].Exit.Return.SourcePC = &f.Blocks[0].PC },
		func(f *RoutineFlow) { f.Blocks[3].Instructions[0][0] = Return{} },
		func(f *RoutineFlow) { f.Blocks[3].Instructions[0][0] = Return{Long: true, SourcePC: &f.Blocks[3].PC} },
		func(f *RoutineFlow) { f.Blocks[3].Instructions[0][0] = Goto{} },
		func(f *RoutineFlow) {
			f.Blocks[3].Instructions = slices.Insert(f.Blocks[3].Instructions, 0, []Op{IncReg{Reg: Y, Delta: 1}})
		},
		func(f *RoutineFlow) {
			f.Blocks[3].PC += 0x10000
			f.Blocks[0].Exit.Edges[1].PC = f.Blocks[3].PC
		},
		func(f *RoutineFlow) {
			f.Blocks[0].Instructions[0] = []Op{IncMem{Seg: SegRef{Kind: Direct}, Width: 2, Delta: 1}}
		},
	} {
		f := threadedReturnFixture()
		mutate(&f)
		if p := f.ThreadedReturn(); p != nil {
			t.Fatalf("unsafe return %d %+v", i, p)
		}
	}
}

func TestThreadedReturnStopsBeforeUnprovenSuffix(t *testing.T) {
	for i, mutate := range []func(*FlowBlock){
		func(b *FlowBlock) { b.Exit.Opaque = true },
		func(b *FlowBlock) { b.Instructions[0] = []Op{IncMem{Seg: SegRef{Kind: Direct}, Width: 2, Delta: -1}} },
		func(b *FlowBlock) { b.Instructions[0] = []Op{PushReg{Reg: X}} },
		func(b *FlowBlock) { b.Exit.Edges[0].M = 1 },
	} {
		f := threadedReturnFixture()
		mutate(&f.Blocks[1])
		if p := f.ThreadedReturn(); p == nil || len(p.Nodes) != 1 || p.Nodes[0].Next[0] != 1 {
			t.Fatalf("suffix %d lost safe first test or included a barrier %+v", i, p)
		}
	}
	f := threadedReturnFixture()
	f.Blocks[1].Exit.Edges[0] = FlowEdge{Target: 0, PC: f.Blocks[0].PC, Kind: FlowNext}
	if p := f.ThreadedReturn(); p == nil || len(p.Nodes) != 2 {
		t.Fatalf("unrolled a cycle %+v", p)
	}
}

func TestThreadedReturnBudgets(t *testing.T) {
	for _, stores := range []bool{false, true} {
		f := threadedReturnFixture()
		model, want := f.Blocks[0], 5
		if stores {
			model, want = f.Blocks[1], 3 // the first test has no writes, the next two have two each
		}
		prev := 0
		for i := 0; i < 6; i++ {
			b := model
			b.PC = 0x803000 + uint32(i*32)
			b.Exit.Edges = slices.Clone(model.Exit.Edges)
			f.Blocks[prev].Exit.Edges[0] = FlowEdge{Kind: FlowNext, Target: len(f.Blocks), PC: b.PC}
			prev = len(f.Blocks)
			f.Blocks = append(f.Blocks, b)
		}
		if p := f.ThreadedReturn(); p == nil || len(p.Nodes) != want || p.Nodes[want-1].Next[0] != 3+want {
			t.Fatalf("stores %t: expected %d tests, got %+v", stores, want, p)
		}
	}
}
