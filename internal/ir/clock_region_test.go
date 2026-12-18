package ir

import (
	"slices"
	"testing"
)

// Each conditional can leave the loop through the same ordinary label.
// The last node is an unsupported path that can also return to the cycle.
func clockTestFlow(sizes ...int) RoutineFlow {
	var f RoutineFlow
	for _, n := range sizes {
		first := len(f.Blocks)
		exit := first + n
		for i := first; i < exit; i++ {
			next := first + (i-first+1)%n
			f.Blocks = append(f.Blocks, FlowBlock{
				PC: uint32(i + 1),
				Instructions: [][]Op{
					{IncReg{Reg: X, Delta: 1}},
					{CondBranch{Flag: ZF, TakeIf: 1}},
				},
				Exit: FlowExit{Edges: []FlowEdge{
					{Kind: FlowNext, Target: next, PC: uint32(next + 1)},
					{Kind: FlowTaken, Target: exit, PC: uint32(exit + 1)},
				}},
			})
		}
		f.Blocks = append(f.Blocks, FlowBlock{
			PC: uint32(exit + 1), Instructions: [][]Op{{PushReg{Reg: A, StaticM: new(uint8)}}},
			Exit: FlowExit{Edges: []FlowEdge{{Kind: FlowNext, Target: first, PC: uint32(first + 1)}}},
		})
	}
	return f
}

func TestClockRegionsSelectDisjointCycles(t *testing.T) {
	f := clockTestFlow(4, 8)
	f.Entry = 2
	// The larger SCC is entered via a side path to an interior label.
	f.Blocks[13].Exit.Edges[0] = FlowEdge{Kind: FlowNext, Target: 9, PC: 10}
	regions := f.ClockRegions(nil)
	if len(regions) != 2 || len(regions[0].Nodes) != 8 || regions[0].Nodes[0] != 9 ||
		len(regions[1].Nodes) != 4 || regions[1].Nodes[0] != f.Entry {
		t.Fatalf("wrong cycles, priority or headers: %+v", regions)
	}
	seen := make(map[int]bool)
	for _, r := range regions {
		for _, i := range r.Nodes {
			if i == 4 || i == 13 || seen[i] {
				t.Fatalf("barrier or duplicate %d in %+v", i, regions)
			}
			seen[i] = true
		}
	}
	blocked := make([]bool, len(f.Blocks))
	blocked[0], blocked[13] = true, true
	if got := f.ClockRegions(blocked); len(got) != 1 || !slices.Equal(got[0].Nodes, regions[0].Nodes) {
		t.Fatalf("blocked interior or side exit mishandled: %+v", got)
	}
}

func TestClockRegionsValidateAllEdges(t *testing.T) {
	for name, change := range map[string]func(*FlowBlock){
		"external":          func(b *FlowBlock) { b.Exit.Edges[1].Target = -1 },
		"missing":           func(b *FlowBlock) { b.Exit.Edges[1].Target = 99 },
		"wrong PC":          func(b *FlowBlock) { b.Exit.Edges[1].PC++ },
		"wrong mode":        func(b *FlowBlock) { b.Exit.Edges[1].M = 1 },
		"opaque":            func(b *FlowBlock) { b.Exit.Opaque = true },
		"indirect":          func(b *FlowBlock) { b.Exit.Indexed = &HandlerKey{} },
		"call":              func(b *FlowBlock) { b.Exit.Call = &Call{} },
		"wrong role":        func(b *FlowBlock) { b.Exit.Edges[0].Kind = FlowJump },
		"bad condition":     func(b *FlowBlock) { b.Instructions[1][0] = CondBranch{Flag: ZF, TakeIf: 2} },
		"missing condition": func(b *FlowBlock) { b.Instructions = b.Instructions[:1] },
	} {
		t.Run(name, func(t *testing.T) {
			f := clockTestFlow(8)
			change(&f.Blocks[0])
			if got := f.ClockRegions(nil); len(got) != 0 {
				t.Fatalf("selected malformed cycle: %+v", got)
			}
		})
	}
}

func TestClockRegionsCapsAndTransfers(t *testing.T) {
	f := clockTestFlow(ClockRegionMinNodes)
	// Retain a single conditional exit with mixed jumps and fall-throughs.
	for i := 1; i < ClockRegionMinNodes; i++ {
		b := &f.Blocks[i]
		b.Exit.Edges = b.Exit.Edges[:1]
		if i%2 == 0 {
			b.Instructions = b.Instructions[:1]
		} else {
			b.Instructions[1] = []Op{Goto{}}
			b.Exit.Edges[0].Kind = FlowJump
		}
		if body, br, ok := ClockBody(*b); !ok || br != nil || len(body) != 1 {
			t.Fatalf("incorrect transfer body for %d: %v %v %v", i, body, br, ok)
		}
	}
	if got := f.ClockRegions(nil); len(got) != 1 {
		t.Fatalf("lost cycle with one conditional exit: %+v", got)
	}
	b := &f.Blocks[0]
	b.Exit.Edges[1].Target, b.Exit.Edges[1].PC = 0, 1
	if got := f.ClockRegions(nil); len(got) != 0 {
		t.Fatal("selected a loop without a side exit")
	}
	for _, n := range []int{ClockRegionMinBranches - 1, ClockRegionMaxNodes + 1} {
		if got := clockTestFlow(n).ClockRegions(nil); len(got) != 0 {
			t.Fatalf("selected cycle of %d blocks", n)
		}
	}
	f = clockTestFlow(8)
	for range ClockRegionMaxInstructions {
		f.Blocks[0].Instructions = append([][]Op{{Nop{}}}, f.Blocks[0].Instructions...)
	}
	if got := f.ClockRegions(nil); len(got) != 0 {
		t.Fatal("oversized cycle selected")
	}
}

func TestClockBodyMemoryAndAccumulatorWidth(t *testing.T) {
	x, y := X, Y
	v := Value{ID: 1}
	f := clockTestFlow(8)
	b := &f.Blocks[0]
	b.Instructions = [][]Op{
		{SepFlags{Mask: 0x20}},
		{Read{Seg: SegRef{Kind: Direct, Offset: 0xff, Index: &x}, Width: 1, Out: v}, BitTest{Operand: v, Width: 1}},
		{IncReg{Reg: X, Delta: 1}},
		{ReadReg{Reg: A, Out: v}, Write{Seg: SegRef{Kind: AbsoluteBank, Offset: 0xfffe, Index: &x}, Width: 1, Src: v}},
		{SetFlag{Flag: C, Value: 1}},
		{IncMem{Seg: SegRef{Kind: AbsoluteBank, Offset: 0xff01, Index: &x}, Width: 1, Delta: -1}},
		{Read{Seg: SegRef{Kind: WorkRAM, Offset: 0x1ffff}, Width: 1, Out: v}, WriteReg{Reg: A, Src: v, Width: 1}},
		{IncMem{Seg: SegRef{Kind: Direct, Index: &y}, Width: 1, Delta: 1}},
		{CondBranch{Flag: C, TakeIf: 0}},
	}
	for i := range b.Exit.Edges {
		b.Exit.Edges[i].M = 1
	}
	body, br, ok := ClockBody(*b)
	if !ok || len(body) != len(b.Instructions)-1 || br == nil || br.Flag != C || br.TakeIf != 0 {
		t.Fatalf("wrong body or condition: %v %v %v", body, br, ok)
	}
	// Both outgoing edges have the right width but the destination
	// labels are still the old variants.
	if got := f.ClockRegions(nil); len(got) != 0 {
		t.Fatal("selected mismatched guest width labels")
	}
	f.Blocks[1].M = 1
	f.Blocks[1].Instructions[0] = []Op{RepFlags{Mask: 0x20}}
	b.Exit.Edges[1].Target, b.Exit.Edges[1].PC = 1, 2
	if got := f.ClockRegions(nil); len(got) != 1 {
		t.Fatalf("failed to follow M changes: %v", got)
	}
}

func TestClockBodyRejectsUnsafeOperands(t *testing.T) {
	x := X
	dp := SegRef{Kind: Direct, Offset: 3, Index: &x}
	v := Value{ID: 1}
	for name, ops := range map[string][][]Op{
		"index changed before read":   {{IncReg{Reg: X, Delta: 1}}, {Read{Seg: dp, Width: 2, Out: v}}},
		"index changed before write":  {{IncReg{Reg: X, Delta: -1}}, {ReadReg{Reg: A, Out: v}, Write{Seg: dp, Width: 2, Src: v}}},
		"index changed before modify": {{ReadReg{Reg: A, Out: v}, WriteReg{Reg: X, Src: v}}, {IncMem{Seg: dp, Width: 1, Delta: -1}}},
		"no width":                    {{Read{Seg: dp, Out: v}}},
		"modify width":                {{IncMem{Seg: dp, Width: 3, Delta: -1}}},
		"bad delta":                   {{IncMem{Seg: dp, Width: 1, Delta: 2}}},
		"store width":                 {{ReadReg{Reg: A, Out: v}, Write{Seg: dp, Width: 3, Src: v}}},
		"unknown op":                  {{struct{}{}}},
		"unknown value":               {{Write{Seg: dp, Width: 2, Src: v}}},
		"physical wrap":               {{Read{Seg: SegRef{Kind: WorkRAM, Offset: 0x1ffff}, Width: 2, Out: v}}},
		"physical indexed":            {{Read{Seg: SegRef{Kind: WorkRAM, Index: &x}, Width: 2, Out: v}}},
		"observed":                    {{Read{SitePC: 0x100, Seg: dp, Width: 2, Out: v}}},
		"indirect":                    {{Read{Seg: SegRef{Kind: DPIndirect}, Width: 2, Out: v}}},
		"long":                        {{Read{Seg: SegRef{Kind: Long, Bank: new(byte)}, Width: 2, Out: v}}},
		"stack":                       {{PushReg{Reg: A, StaticM: new(uint8)}}},
		"flags":                       {{SepFlags{Mask: 0x10}}},
		"index width":                 {{RepFlags{Mask: 0x10}}},
	} {
		t.Run(name, func(t *testing.T) {
			b := FlowBlock{Instructions: ops, Exit: FlowExit{Edges: []FlowEdge{{Kind: FlowNext, Target: 0}}}}
			if _, _, ok := ClockBody(b); ok {
				t.Fatalf("accepted unsupported operand: %v", ops)
			}
		})
	}
}

func TestClockDirectBoundsTracksEntryValues(t *testing.T) {
	x, y := X, Y
	load := func(reg *Reg, offset uint32) []Op {
		return []Op{Read{Seg: SegRef{Kind: Direct, Offset: offset, Index: reg}, Width: 2}}
	}
	body := [][]Op{
		load(nil, 5),
		{Transfer{Source: X, Destination: Y}},
		{Transfer{Source: A, Destination: X}},
		{IncReg{Reg: A, Delta: 1}}, // X still uses the entry A bound.
		load(&x, 17),
		{IncMem{Seg: SegRef{Kind: Direct, Index: &x, Offset: 8}, Width: 2, Delta: 1}},
		load(&y, 7),
	}
	for m := uint8(0); m < 2; m++ {
		for xFlag := uint8(0); xFlag < 2; xFlag++ {
			got, ok := ClockDirectBounds(body, m, xFlag)
			if !ok || len(got) != 3 || got[""] != 7 || got[A] != 19 || got[X] != 9 {
				t.Fatalf("M%dX%d: wrong direct-page preflight %v, %t", m, xFlag, got, ok)
			}
		}
	}
	chain := [][]Op{
		{Transfer{Source: X, Destination: A}},
		{Transfer{Source: Y, Destination: X}},
		load(&x, 1),
		{Transfer{Source: A, Destination: X}},
		load(&x, 4),
	}
	if got, ok := ClockDirectBounds(chain, 0, 0); !ok || got[X] != 6 || got[Y] != 3 {
		t.Fatalf("wrong transfer chain guard: %v, %t", got, ok)
	}
	if _, ok := ClockDirectBounds(chain, 1, 0); ok {
		t.Fatal("narrow TXA mixes the old high byte of A with the low byte of X")
	}
	withSep := append([][]Op{{SepFlags{Mask: 0x20}}}, chain...)
	if _, ok := ClockDirectBounds(withSep, 0, 0); ok {
		t.Fatal("SEP must change the transfer proof within a block")
	}
	withRep := append([][]Op{{RepFlags{Mask: 0x20}}}, chain...)
	if _, ok := ClockDirectBounds(withRep, 1, 0); !ok {
		t.Fatal("REP makes the full transfer provable")
	}
}
