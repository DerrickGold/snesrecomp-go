package ir

import "testing"

func decisionFixture(m, x uint8) RoutineFlow {
	bs := make([]FlowBlock, 4)
	for i := range bs {
		bs[i] = FlowBlock{PC: 0x802000 + uint32(16*i), M: m, X: x}
	}
	edge := func(id int, kind EdgeKind) FlowEdge {
		return FlowEdge{Target: id, Kind: kind, PC: bs[id].PC, M: m, X: x}
	}
	a, b := Value{1}, Value{2}
	for i := 0; i < 2; i++ {
		w := 2 - int(m)
		bs[i].Instructions = [][]Op{
			{Read{Width: w, Seg: SegRef{Kind: Direct, Offset: 4}, Out: a}, WriteReg{Reg: A, Src: a}, SetNZ{Src: a, Width: w}},
			{ConstI{Value: 33, Width: w, Out: a}, ReadReg{Reg: A, Out: b}, Alu{Kind: Compare, Width: w, LHS: b, RHS: a}},
			{CondBranch{Flag: C, TakeIf: 1}},
		}
		bs[i].Exit.Edges = []FlowEdge{edge(i+1, FlowNext), edge(3, FlowTaken)}
	}
	return RoutineFlow{Blocks: bs}
}

func TestDecisionGraphs(t *testing.T) {
	for m := range uint8(2) {
		for x := range uint8(2) {
			f := decisionFixture(m, x)
			g := f.DecisionGraphs()
			if len(g) != 1 || len(g[0].Nodes) != 2 || g[0].Reads != 2 || g[0].Instructions != 6 || g[0].InLoop {
				t.Fatalf("M%dX%d: %+v", m, x, g)
			}
			f.Blocks[1].Exit.Edges[1] = FlowEdge{Kind: FlowTaken, Target: 0, PC: f.Blocks[0].PC, M: m, X: x}
			if g = f.DecisionGraphs(); len(g) != 2 || !g[0].InLoop || len(g[0].Nodes) != 2 {
				t.Fatalf("back edge: %+v", g)
			}
		}
	}
}

func TestDecisionRefusesEffects(t *testing.T) {
	for _, change := range []func(*FlowBlock){
		func(b *FlowBlock) { b.Exit.Opaque = true },
		func(b *FlowBlock) { b.Exit.Frame = CallerFrame },
		func(b *FlowBlock) { b.Exit.Edges[1].X = 1 },
		func(b *FlowBlock) { b.Exit.Edges[0].Kind = FlowDispatch },
		func(b *FlowBlock) { b.Exit.Edges[0].Target = -1 },
		func(b *FlowBlock) { b.Exit.Edges[0].PC++ },
		func(b *FlowBlock) { b.Instructions[1] = []Op{Write{}} },
		func(b *FlowBlock) { b.Instructions[1] = []Op{RepFlags{}} },
		func(b *FlowBlock) { b.Instructions[1] = []Op{WriteReg{Reg: X, Src: Value{1}}} },
		func(b *FlowBlock) {
			b.Instructions[0][0] = Read{Out: Value{1}, Width: 2, Seg: SegRef{Kind: AbsoluteBank, Offset: 0x1fff}}
		},
		func(b *FlowBlock) {
			b.Instructions[0][0] = Read{Out: Value{1}, Width: 1, Seg: SegRef{Kind: Direct}, SitePC: 3}
		},
		func(b *FlowBlock) { b.Instructions[2][0] = CondBranch{Flag: XF, TakeIf: 1} },
	} {
		f := decisionFixture(0, 0)
		change(&f.Blocks[1])
		if len(f.DecisionGraphs()) != 0 {
			t.Errorf("unsafe graph: %+v", f.Blocks[1])
		}
	}
}
