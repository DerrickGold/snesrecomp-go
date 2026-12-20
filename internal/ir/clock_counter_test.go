package ir

import "testing"

func TestClockCounterRejectsOtherEffects(t *testing.T) {
	// Each entry modifies a known-good A-shift loop in a different way.
	sample := func() RoutineFlow {
		return RoutineFlow{Blocks: []FlowBlock{
			{PC: 0x8200,
				Instructions: [][]Op{composeShift(0, ASL, 2, 0), {IncReg{Reg: Y, Delta: -1}}, {CondBranch{Flag: ZF}}},
				Exit:         FlowExit{Edges: []FlowEdge{{Kind: FlowNext, Target: 1, PC: 0x8204}, {Kind: FlowTaken, Target: 0, PC: 0x8200}}}},
			{PC: 0x8204},
		}}
	}
	if f := sample(); f.ClockCounterAt(0) == nil || f.CountedLoopAt(0) != nil {
		t.Fatal("clocked loop must require an owner")
	}
	for name, change := range map[string]func(*FlowBlock){
		"opaque":           func(b *FlowBlock) { b.Exit.Opaque = true },
		"call":             func(b *FlowBlock) { b.Exit.Call = &Call{} },
		"computed":         func(b *FlowBlock) { b.Exit.Indexed = &HandlerKey{} },
		"external target":  func(b *FlowBlock) { b.Exit.Edges[1].Target = -1 },
		"new width":        func(b *FlowBlock) { b.Exit.Edges[1].X = 1 },
		"no exit":          func(b *FlowBlock) { b.Exit.Edges[0].Target = 0; b.Exit.Edges[0].PC = b.PC },
		"no branch":        func(b *FlowBlock) { b.Instructions = b.Instructions[:2] },
		"dead count":       func(b *FlowBlock) { b.Instructions[1] = []Op{IncReg{Reg: Y, Delta: 0}} },
		"counter alias":    func(b *FlowBlock) { b.Instructions[1] = []Op{IncReg{Reg: A, Delta: -1}} },
		"wrong write":      func(b *FlowBlock) { b.Instructions[0] = composeShift(0, ASL, 2, 1) },
		"wrong width":      func(b *FlowBlock) { b.Instructions[0] = composeShift(0, LSR, 1, 1) },
		"mixed directions": func(b *FlowBlock) { b.Instructions = append([][]Op{composeShift(1, LSR, 2, 0)}, b.Instructions...) },
		"rotate":           func(b *FlowBlock) { b.Instructions[0] = []Op{ShiftRun{Kind: ROR, Count: 2, Width: 2}} },
		"crossed operands": func(b *FlowBlock) { b.Instructions[0][2] = WriteReg{Reg: A, Src: Value{ID: 8}} },
		"poll": func(b *FlowBlock) {
			b.Instructions[0] = []Op{Read{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x4210}, Width: 2}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := sample()
			change(&f.Blocks[0])
			if f.ClockCounterAt(0) != nil {
				t.Fatal("unsafe path accepted")
			}
		})
	}
}
