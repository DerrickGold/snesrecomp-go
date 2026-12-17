package ir

import (
	"slices"
	"testing"
)

func threadedPrefixFixture() RoutineFlow {
	f := decisionFixture(0, 0)
	x := X
	a, b, c := Value{1}, Value{2}, Value{3}
	load := []Op{Read{Seg: SegRef{Kind: Direct, Offset: 14, Index: &x}, Width: 2, Out: a}, WriteReg{Reg: A, Src: a}}
	store := func(offset uint32) []Op {
		return []Op{ReadReg{Reg: A, Out: a}, Write{Seg: SegRef{Kind: Direct, Offset: offset}, Width: 2, Src: a}}
	}
	// The first block must check its loaded index at the read. The second
	// can check all its addresses before any writes, using that same index.
	f.Blocks[0].Instructions = append([][]Op{
		{Transfer{Source: X, Destination: Y}},
		{Read{Seg: SegRef{Kind: Direct, Offset: 2}, Width: 2, Out: a}, WriteReg{Reg: X, Src: a}},
		load,
	}, f.Blocks[0].Instructions[1:]...)
	f.Blocks[1].Instructions = append([][]Op{
		store(4), load, store(6),
		{ReadReg{Reg: A, Out: a}, ConstI{Value: 2, Width: 2, Out: b}, Alu{Kind: Add, Width: 2, LHS: a, RHS: b, Out: &c}, WriteReg{Reg: A, Src: c}},
	}, f.Blocks[1].Instructions[1:]...)
	f.Blocks[2].Instructions = [][]Op{store(10)}
	f.Blocks[2].Exit = FlowExit{Indexed: &HandlerKey{}, Edges: []FlowEdge{{Target: 0, PC: f.Blocks[0].PC, Kind: FlowNext}}}
	f.Blocks[3].Instructions = [][]Op{store(12), {Return{}}}
	f.Blocks[3].Exit.Return = &Return{}
	return f
}

func TestThreadedPrefixLocalChecks(t *testing.T) {
	f := threadedPrefixFixture()
	p := f.ThreadedPrefix()
	if p == nil || !p.Binary || !slices.Equal(p.Members, []int{0, 1}) || !slices.Equal(p.Exits, []int{2, 3}) {
		t.Fatalf("unexpected prefix %+v", p)
	}
	first, second := p.Nodes[0], p.Nodes[1]
	if first.Preflight || first.Memory.Reads != 2 || first.Branch == nil || len(first.Body) != 4 || !slices.Equal(first.Next, []int{1, -2}) {
		t.Fatalf("expected read checks at point of use %+v", first)
	}
	if !second.Preflight || second.Memory.Writes != 2 || second.Memory.Reads != 1 || len(second.Body) != 5 ||
		!slices.Equal(second.Next, []int{-1, -2}) || !slices.Equal(second.Memory.Guards, []WRAMGuard{
		{Direct: true, Limit: 0x1ff8}, {Direct: true, Index: X, Limit: 0x1ff0},
	}) {
		t.Fatalf("expected combined guards before stores %+v", second)
	}
	if len(f.Blocks[0].Instructions) != 5 || len(f.Blocks[1].Instructions) != 6 || len(f.Blocks[2].Instructions) != 1 {
		t.Fatal("changed original execution")
	}
}

func TestThreadedPrefixStorePreflight(t *testing.T) {
	f := threadedPrefixFixture()
	b := &f.Blocks[1]
	b.Instructions[0] = []Op{Transfer{Source: Y, Destination: X}}
	if p := f.ThreadedPrefix(); p == nil || !p.Nodes[1].Preflight || p.Nodes[1].Memory.Guards[0].Index != Y {
		t.Fatalf("lost entry-relative transfer %+v", p)
	}
	b.Instructions[0] = []Op{IncMem{Seg: SegRef{Kind: Direct}, Width: 2, Delta: 1}}
	if p := f.ThreadedPrefix(); p == nil || !p.Nodes[1].Preflight || p.Nodes[1].Memory.Writes != 2 {
		t.Fatalf("missing read-modify-write guard %+v", p)
	}
	b.Instructions = slices.Insert(b.Instructions, 1, f.Blocks[0].Instructions[1])
	if p := f.ThreadedPrefix(); p != nil {
		t.Fatalf("can reject after committing a read-modify-write %+v", p)
	}
}

func TestThreadedPrefixJoinAndBackedge(t *testing.T) {
	for mode := range uint8(4) {
		m, x := mode>>1, mode&1
		f := decisionFixture(m, x)
		// Nonzero root splits, then paths merge at block 1. The backedge
		// goes through the original root even though it has a prefix node.
		f.Entry = 2
		root := &f.Blocks[2]
		root.Instructions = f.Blocks[0].Instructions
		root.Exit.Edges = []FlowEdge{
			{Kind: FlowNext, Target: 0, PC: f.Blocks[0].PC, M: m, X: x},
			{Kind: FlowTaken, Target: 1, PC: f.Blocks[1].PC, M: m, X: x},
		}
		p := f.ThreadedPrefix()
		if p == nil || p.Binary || !slices.Equal(p.Members, []int{2, 0, 1}) || !slices.Equal(p.Exits, []int{2, 3}) ||
			!slices.Equal(p.Nodes[0].Next, []int{1, 2}) || !slices.Equal(p.Nodes[1].Next, []int{2, -2}) || !slices.Equal(p.Nodes[2].Next, []int{-1, -2}) {
			t.Fatalf("mode %d %+v", mode, p)
		}
	}
}

func TestThreadedPrefixBarriers(t *testing.T) {
	for i, mutate := range []func(*RoutineFlow){
		func(f *RoutineFlow) { f.Entry = -1 },
		func(f *RoutineFlow) { f.callProofs = true },
		func(f *RoutineFlow) { f.Blocks[1].Exit.Opaque = true },
		func(f *RoutineFlow) { f.Blocks[1].Exit.Frame = CallerFrame },
		func(f *RoutineFlow) { f.Blocks[1].Exit.Call = &Call{} },
		func(f *RoutineFlow) { f.Blocks[1].Exit.Return = &Return{} },
		func(f *RoutineFlow) { f.Blocks[1].Exit.Edges[0].M++ },
		func(f *RoutineFlow) { f.Blocks[1].Exit.Edges[0].Target = -1 },
		func(f *RoutineFlow) { f.Blocks[1].Exit.Edges[0].PC++ },
		func(f *RoutineFlow) { f.Blocks[1].Instructions[1] = []Op{RepFlags{Mask: 0x20}} },
		func(f *RoutineFlow) {
			f.Blocks[1].Instructions[1] = []Op{Read{SitePC: 1, Seg: SegRef{Kind: Direct}, Width: 2, Out: Value{1}}}
		},
		func(f *RoutineFlow) { f.Blocks[0].Instructions[0] = f.Blocks[1].Instructions[0] },
		func(f *RoutineFlow) { f.Blocks[0].Instructions[0] = []Op{ShiftRun{ASL, 2, 0, 3}} },
	} {
		f := threadedPrefixFixture()
		mutate(&f)
		if p := f.ThreadedPrefix(); p != nil {
			t.Fatalf("unsafe prefix %d %+v", i, p)
		}
	}
	f := threadedPrefixFixture()
	f.ComposedScalars = true
	f.Blocks[0].Instructions[0] = []Op{ShiftRun{ASL, 2, 0, 3}}
	if f.ThreadedPrefix() == nil {
		t.Fatal("lost composed scalar support")
	}
}

func TestThreadedPrefixBudgets(t *testing.T) {
	// Entry has three instructions. Follow its fall-through path until
	// the next complete block would exceed the size or instruction limit.
	for _, tc := range []struct{ width, want int }{{1, 10}, {15, 4}} {
		f := decisionFixture(0, 0)
		f.Blocks = append(f.Blocks[:1], make([]FlowBlock, 12)...)
		for i := 1; i < len(f.Blocks); i++ {
			f.Blocks[i].PC = f.Blocks[0].PC + uint32(16*i)
			if i < len(f.Blocks)-1 {
				for range tc.width {
					f.Blocks[i].Instructions = append(f.Blocks[i].Instructions, []Op{IncReg{Reg: X, Delta: 1}})
				}
				f.Blocks[i].Exit.Edges = []FlowEdge{{Kind: FlowNext, Target: i + 1, PC: f.Blocks[i].PC + 16}}
			}
		}
		f.Blocks[0].Exit.Edges[1] = FlowEdge{Kind: FlowTaken, Target: 12, PC: f.Blocks[12].PC}
		p := f.ThreadedPrefix()
		if p == nil || len(p.Nodes) != tc.want || !slices.Equal(p.Exits, []int{tc.want, 12}) || !slices.Equal(p.Nodes[tc.want-1].Next, []int{-1}) {
			t.Fatalf("width %d: lost side exit at limit %+v", tc.width, p)
		}
	}
}
