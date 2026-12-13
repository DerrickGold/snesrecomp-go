package ir

import "testing"

func storeFixture() RoutineFlow {
	f := decisionFixture(0, 0)
	b := &f.Blocks[0]
	x := X
	a := Value{ID: 1}
	b.Instructions = [][]Op{
		{Read{Seg: SegRef{Kind: Direct, Index: &x}, Width: 2, Out: a}, WriteReg{Reg: A, Src: a}},
		{ReadReg{Reg: A, Out: a}, Write{Seg: SegRef{Kind: Direct, Offset: 4, Index: &x}, Width: 1, Src: a}},
		{IncReg{Reg: X, Delta: 1}},
		{ReadReg{Reg: A, Out: a}, Write{Seg: SegRef{Kind: AbsoluteBank, Offset: 5, Index: &x}, Width: 2, Src: a}},
		{CondBranch{Flag: ZF, TakeIf: 0}},
	}
	b.Exit.Edges[1] = FlowEdge{Kind: FlowTaken, Target: 0, PC: b.PC}
	f.Blocks[1].Exit.Opaque = true
	return f
}

func TestWRAMRegionProof(t *testing.T) {
	f := storeFixture()
	if len(f.DecisionGraphs()) != 0 {
		t.Fatal("read-only policy admitted a store")
	}
	regions := f.WRAMRegions()
	if len(regions) != 1 || !regions[0].Cycle || regions[0].Writes != 2 || regions[0].Reads != 1 {
		t.Fatalf("%+v", regions)
	}
	b := regions[0].Blocks[0]
	if !b.CheckDB || len(b.Guards) != 2 || b.Guards[0] != (WRAMGuard{Index: X, Direct: true, Limit: 0x1ffb}) ||
		b.Guards[1] != (WRAMGuard{Index: X, Delta: 1, Limit: 0x1ff9}) {
		t.Fatalf("bad bounds: %+v", b)
	}
	y := Y
	f.Blocks[0].Instructions[3][1] = Write{Seg: SegRef{Kind: WorkRAM, Offset: 0x1fffe, Index: &y}, Width: 2, Src: Value{1}}
	b, ok := f.wramBlock(0)
	if !ok || b.CheckDB || b.Guards[1] != (WRAMGuard{Index: Y, Limit: 0}) {
		t.Fatal(b)
	}
}

func TestWRAMRejectUnknownEffects(t *testing.T) {
	for _, seg := range []SegRef{
		{Kind: WorkRAM, Offset: 0x1ffff}, {Kind: Direct, Offset: 0x100}, {Kind: AbsoluteBank, Offset: 0x1fff},
		{Kind: Long}, {Kind: Stack}, {Kind: DPIndirect}, {Kind: Direct, AddressParameter: &Parameter{}},
	} {
		f := storeFixture()
		f.Blocks[0].Instructions[3][1] = Write{Width: 2, Src: Value{1}, Seg: seg}
		if _, ok := f.wramBlock(0); ok {
			t.Fatalf("unsafe store %+v", seg)
		}
	}
	for _, mutate := range []func(*FlowBlock){
		func(b *FlowBlock) { b.Instructions[2] = []Op{Transfer{Source: A, Destination: X}} },
		func(b *FlowBlock) {
			b.Instructions[2] = []Op{ConstI{Value: 3, Width: 2, Out: Value{1}}, WriteReg{Reg: X, Src: Value{1}}}
		},
		func(b *FlowBlock) {
			b.Instructions[0][0] = Read{SitePC: 1, Seg: SegRef{Kind: Direct}, Width: 2, Out: Value{1}}
		},
		func(b *FlowBlock) { b.Instructions[2] = []Op{SetFlag{Flag: DF, Value: 1}} },
		func(b *FlowBlock) { b.Exit.Call = &Call{} },
		func(b *FlowBlock) { b.Exit.Opaque = true },
		func(b *FlowBlock) { b.Exit.Edges[1].M = 1 },
		func(b *FlowBlock) { b.Exit.Edges[0].Target = -1 },
		func(b *FlowBlock) { b.Exit.Edges[0].Target = 0; b.Exit.Edges[0].PC = b.PC },
		func(b *FlowBlock) { b.Instructions[2] = []Op{SetFlag{Flag: C, Value: 0}} },
	} {
		f := storeFixture()
		mutate(&f.Blocks[0])
		if len(f.WRAMRegions()) != 0 {
			t.Fatalf("unsafe cycle: %+v", f.Blocks[0])
		}
	}
}

func TestWRAMComposedIndexSteps(t *testing.T) {
	for _, delta := range []int{-maxIncrementDelta, -4, 2, maxIncrementDelta} {
		f := storeFixture()
		f.Blocks[0].Instructions[2] = []Op{IncReg{Reg: X, Delta: delta}}
		regions := f.WRAMRegions()
		if len(regions) != 1 || regions[0].Blocks[0].Guards[1].Delta != delta {
			t.Fatalf("lost composed index step %d: %+v", delta, regions)
		}
		if _, ok := decisionInstruction(f.Blocks[0].Instructions[2], false); ok {
			t.Fatal("changed existing read-only selection")
		}
	}
	for _, delta := range []int{-maxIncrementDelta - 1, 0, maxIncrementDelta + 1} {
		f := storeFixture()
		f.Blocks[0].Instructions[2] = []Op{IncReg{Reg: X, Delta: delta}}
		if len(f.WRAMRegions()) != 0 {
			t.Fatalf("accepted invalid or non-progressing cycle with step %d", delta)
		}
	}
}
