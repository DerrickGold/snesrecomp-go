package ir

import "testing"

func TestInterruptTransfers(t *testing.T) {
	pc, base, nested, child := uint32(0x8180f0), uint16(0x9000), uint32(0x818100), uint32(0x829000)
	table := Call{Indirect: true, SourcePC: &pc, TableBase: &base}
	direct := Call{Long: true, SourcePC: &nested, Target: &child}
	f := RoutineFlow{Blocks: []FlowBlock{
		{PC: pc, Instructions: [][]Op{{table}}, Exit: FlowExit{Frame: CalleeFrame, Opaque: true, Call: &table, Edges: []FlowEdge{
			{Kind: FlowResume, Target: 1, PC: pc + 3}, {Kind: FlowDispatch, Target: 2, PC: nested}, {Kind: FlowDispatch, Target: -1, PC: 0x818200}}}},
		{PC: pc + 3, Instructions: [][]Op{{IndirectGoto{Seg: SegRef{Kind: AbsoluteIndirect, Offset: 0x1ffe}}}}},
		{PC: nested, Instructions: [][]Op{{direct}}, Exit: FlowExit{Frame: CalleeFrame, Call: &direct, Edges: []FlowEdge{{Kind: FlowResume, Target: 0, PC: pc}}}},
		{PC: 0x8800, Instructions: [][]Op{{IndirectGoto{Seg: SegRef{Kind: AbsoluteIndirect, Offset: 0x20}}}}},
	}}
	plan := f.InterruptTransfers()
	if plan.Direct[nested] != child || plan.Phases[pc] != base || len(plan.Handlers) != 2 ||
		len(plan.Pointers) != 1 || plan.Pointers[1] != 0x1ffe {
		t.Fatalf("lost independent sites: %+v", plan)
	}
	f.Blocks[0].Exit.Edges[1].M = 1
	if p := f.InterruptTransfers(); len(p.Direct) != 0 || len(p.Phases) != 1 {
		t.Fatal("traversed the wrong M/X variant")
	}
	f.Blocks[0].Exit.Edges[1].M = 0
	f.Blocks[2].Exit.Opaque = true
	if len(f.InterruptTransfers().Direct) != 0 {
		t.Fatal("opaque direct call optimized")
	}
	f.Blocks[0].Exit.Edges[1].Kind = FlowTaken
	if p := f.InterruptTransfers(); len(p.Phases)+len(p.Handlers) != 0 || len(p.Pointers) != 1 {
		t.Fatal("mixed edge roles accepted or independent pointer lost")
	}
	for _, s := range []SegRef{{Kind: AbsoluteIndirect, Offset: 0x1fff}, {Kind: AbsoluteIndirectX}, {Kind: AbsoluteIndirectLong}, {Kind: AbsoluteIndirect, AddressParameter: &Parameter{}}} {
		f.Blocks[1].Instructions[0][0] = IndirectGoto{Seg: s}
		if len(f.InterruptTransfers().Pointers) != 0 {
			t.Fatalf("unsafe word load %+v", s)
		}
	}
}
