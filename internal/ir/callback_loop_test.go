package ir

import "testing"

func callbackFixture(mode uint8) RoutineFlow {
	m, x := mode>>1, mode&1
	v := Value{1}
	pc, table := uint32(0x808100), uint16(0xff00)
	call := Call{SourcePC: &pc, TableBase: &table, Indirect: true}
	s := SegRef{Kind: Direct, Offset: 17}
	f := RoutineFlow{Blocks: []FlowBlock{
		{PC: 0x808000, M: m, X: x, Instructions: [][]Op{{IncReg{Reg: X, Delta: -1}}, {CondBranch{Flag: ZF, TakeIf: 1}}}, Exit: FlowExit{Edges: []FlowEdge{{Kind: FlowNext, PC: 0x808003, Target: 1, M: m, X: x}, {Kind: FlowTaken, PC: 0x808200, Target: 3, M: m, X: x}}}},
		{PC: 0x808003, M: m, X: x, Instructions: [][]Op{{ReadReg{Reg: A, Out: v}, Write{Src: v, Width: 2, Seg: s}}}, Exit: FlowExit{Edges: []FlowEdge{{Kind: FlowNext, PC: 0x808005, Target: 2, M: m, X: x}}}},
		{PC: 0x808005, M: m, X: x, Instructions: [][]Op{{Read{Seg: s, Width: 2, Out: v}, WriteReg{Reg: A, Src: v, Width: 2}}, {call}}, Exit: FlowExit{Call: &call, Opaque: true, Frame: CalleeFrame}},
		{PC: 0x808200, M: m, X: x},
	}}
	for k := uint8(0); k < 4; k++ {
		b := FlowBlock{PC: pc + 3, M: k >> 1, X: k & 1}
		if k == mode {
			b.Instructions = [][]Op{{Goto{}}}
			b.Exit.Edges = []FlowEdge{{Kind: FlowJump, Target: 0, PC: f.Blocks[0].PC, M: m, X: x}}
		}
		e := &f.Blocks[2].Exit
		e.Edges = append(e.Edges, FlowEdge{Kind: FlowResume, Target: len(f.Blocks), PC: b.PC, M: b.M, X: b.X})
		f.Blocks = append(f.Blocks, b)
	}
	return f
}

func TestCallbackLoopProof(t *testing.T) {
	for mode := uint8(0); mode < 4; mode++ {
		f := callbackFixture(mode)
		ps := f.CallbackLoops()
		if len(ps) != 1 {
			t.Fatalf("M/X %d got %+v", mode, ps)
		}
		p := ps[0]
		if p.Root != 0 || len(p.Members) != 4 || len(p.Nodes) != 2 || len(p.Exits) != 4 || p.Forwarded != 1 || !p.State.Inputs.Has(A) || !p.State.Commit[1].After.Has(X) {
			t.Fatalf("bad callback %+v", p)
		}
		for k, exit := range p.Nodes[1].Resume {
			if uint8(k) == mode && exit != 0 || uint8(k) != mode && (exit >= 0 || p.Exits[-exit-1] != 4+k) {
				t.Fatalf("wrong resume %d %d", mode, exit)
			}
		}
		if len(f.Blocks[2].Instructions) != 2 || len(f.Blocks[2].Instructions[0]) != 2 {
			t.Fatal("mutated original graph")
		}
	}
	for i, mutate := range []func([]FlowBlock){
		func(b []FlowBlock) { b[2].Exit.Edges = b[2].Exit.Edges[:3] },
		func(b []FlowBlock) { b[2].Exit.Edges[2].PC++ },
		func(b []FlowBlock) { b[2].Exit.Edges[1] = b[2].Exit.Edges[2] },
		func(b []FlowBlock) { b[2].Exit.Frame = NoFrame },
		func(b []FlowBlock) { b[1].Exit.Opaque = true },
		func(b []FlowBlock) { b[1].Instructions = [][]Op{{RepFlags{Mask: 0x20}}} },
		func(b []FlowBlock) { b[0].Instructions[0] = b[1].Instructions[0] },
		func(b []FlowBlock) {
			b[2].Instructions[0][0] = Read{Seg: SegRef{Kind: Direct}, Width: 2, Out: Value{1}, SitePC: 12}
		},
		func(b []FlowBlock) { b[0].Exit.Edges[1] = FlowEdge{Kind: FlowTaken, PC: b[0].PC, Target: 0} },
		func(b []FlowBlock) { b[2].Exit.Call.Long = true },
		func(b []FlowBlock) {
			b[1].Instructions = [][]Op{{IncMem{Seg: SegRef{Kind: Direct}, Width: 1, Delta: 1}}}
		},
	} {
		f := callbackFixture(0)
		mutate(f.Blocks)
		if len(f.CallbackLoops()) != 0 {
			t.Fatalf("unsafe callback %d", i)
		}
	}
}

func TestCallbackStoreGuard(t *testing.T) {
	f := callbackFixture(0)
	y := Y
	first := f.Blocks[1].Instructions[0]
	after := []Op{Read{Seg: SegRef{Kind: AbsoluteBank, Index: &y, Offset: 0x1ffe}, Width: 2, Out: Value{1}}, WriteReg{Reg: A, Src: Value{1}, Width: 2}}
	f.Blocks[2].Instructions = [][]Op{{Transfer{Source: A, Destination: Y}}, after, f.Blocks[2].Instructions[1]}
	ps := f.CallbackLoops()
	if len(ps) != 1 || len(ps[0].Nodes[1].Memory.Guards) != 2 || ps[0].Nodes[1].Memory.Guards[1].Index != A || ps[0].Nodes[1].Memory.Guards[1].Limit != 0 {
		t.Fatalf("transfer bounds %+v", ps)
	}
	if _, ok := callbackBounds([][]Op{first, f.Blocks[2].Instructions[0], after}, 0, 1); ok {
		t.Fatal("assumed a wide transfer")
	}
	f.Blocks[2].Instructions[0] = []Op{IncReg{Reg: Y, Delta: 1}}
	if len(f.CallbackLoops()) != 0 {
		t.Fatal("could exit after a store")
	}
}
