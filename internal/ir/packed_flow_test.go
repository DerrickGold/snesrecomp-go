package ir

import "testing"

func TestPackedLocalPaths(t *testing.T) {
	makeFlow := func() RoutineFlow {
		f := RoutineFlow{Blocks: make([]FlowBlock, 4)}
		for i := range f.Blocks {
			f.Blocks[i] = FlowBlock{PC: uint32(i + 1), Instructions: [][]Op{{IncReg{Reg: X, Delta: 1}}}}
		}
		f.Blocks[0].Instructions = append(f.Blocks[0].Instructions, []Op{CondBranch{Flag: ZF, TakeIf: 0}})
		f.Blocks[0].Exit.Edges = []FlowEdge{{Kind: FlowNext, PC: 2, Target: 1}, {Kind: FlowTaken, PC: 3, Target: 2}}
		f.Blocks[1].Exit.Edges = []FlowEdge{{Kind: FlowNext, PC: 3, Target: 2}}
		return f
	}
	plan := func(f RoutineFlow, protect bool) []PackedPath {
		return f.PackedPaths([]bool{true, true, false, false}, []bool{false, protect, false, false})
	}
	if p := plan(makeFlow(), false); len(p) != 1 || len(p[0].Nodes) != 2 || p[0].Exit != 2 {
		t.Fatal(p)
	}
	if len(plan(makeFlow(), true)) > 0 {
		t.Fatal("additional landing consumed")
	}
	for i, mutate := range []func(*RoutineFlow){
		func(f *RoutineFlow) { f.Blocks[1].M = 1 },
		func(f *RoutineFlow) { f.Blocks[0].Exit.Edges[1].X = 1 },
		func(f *RoutineFlow) { f.Blocks[0].Exit.Edges[1].Target = -1 },
		func(f *RoutineFlow) { f.Blocks[1].Exit.Call = &Call{} },
		func(f *RoutineFlow) { f.Blocks[1].Exit.Opaque = true },
		func(f *RoutineFlow) { f.Blocks[0].Exit.Frame = CallerFrame },
		func(f *RoutineFlow) { f.Blocks[3].Exit.Edges = []FlowEdge{{Target: 1}} },
		func(f *RoutineFlow) { f.Blocks[0].Instructions[1][0] = CondBranch{Flag: XF} },
		func(f *RoutineFlow) { f.Entry = 1 },
	} {
		f := makeFlow()
		mutate(&f)
		if p := plan(f, false); len(p) > 0 {
			t.Fatal(i, p)
		}
	}
	f := makeFlow()
	f.Blocks[0].Exit.Edges[1] = FlowEdge{Kind: FlowTaken, Target: 0, PC: 1}
	if p := plan(f, true); len(p) != 1 || p[0].Exit != 1 || len(p[0].Nodes) != 1 {
		t.Fatal(p)
	}
}
