package ir

import "testing"

// This graph has no game-specific addresses or data. It exercises both
// copies of the second head load and all five external continuations.
func selectionFixture() RoutineFlow {
	f := RoutineFlow{Blocks: make([]FlowBlock, 9)}
	for i := range f.Blocks {
		f.Blocks[i].PC = uint32(0x123000 + i*12)
	}
	x, y := X, Y
	v, u := Value{1}, Value{2}
	read := func(kind SegKind, index *Reg, off uint32) Read {
		return Read{Seg: SegRef{Kind: kind, Index: index, Offset: off}, Width: 2, Out: v}
	}
	load := func(r Read, reg Reg) []Op { return []Op{r, WriteReg{Reg: reg, Src: v}, SetNZ{Src: v, Width: 2}} }
	cmp := func(r Op, reg Reg) []Op {
		return []Op{r, ReadReg{Reg: reg, Out: u}, Alu{Kind: Compare, LHS: u, RHS: v, Width: 2}}
	}
	head := func(ptr, link, end uint32, branch int) [][]Op {
		return [][]Op{
			load(read(AbsoluteBank, nil, ptr), X), load(read(Direct, &x, link), Y),
			cmp(ConstI{Value: end, Width: 2, Out: v}, Y), {CondBranch{ZF, branch}},
		}
	}
	block := func(i int, body [][]Op, next, taken int) {
		f.Blocks[i].Instructions = body
		f.Blocks[i].Exit.Edges = []FlowEdge{{Kind: FlowNext, Target: next, PC: f.Blocks[next].PC}, {Kind: FlowTaken, Target: taken, PC: f.Blocks[taken].PC}}
	}
	block(0, head(34, 6, 9, 0), 1, 2)
	block(1, head(46, 8, 10, 0), 4, 5)
	block(2, append([][]Op{{Transfer{Y, A}}}, head(46, 8, 10, 1)...), 3, 6)
	block(3, [][]Op{{Transfer{A, X}}, load(read(Direct, &x, 14), A), cmp(read(AbsoluteBank, &y, 17), A), {CondBranch{C, 0}}}, 7, 8)
	return f
}

func TestPrioritySelector(t *testing.T) {
	f := selectionFixture()
	p, ok := f.PrioritySelector(0)
	want := PrioritySelect{Left: SelectHead{34, 6, 9}, Right: SelectHead{46, 8, 10},
		EmptyLeft: 1, NonemptyLeft: 2, CompareKeys: 3, KeyX: 14, KeyY: 17,
		BothEmpty: 4, RightOnly: 5, LeftOnly: 6, LeftWins: 7, RightWins: 8}
	if !ok || p != want {
		t.Fatalf("unexpected selection %+v, matched %v", p, ok)
	}
	for name, change := range map[string]func([]FlowBlock){
		"byte load":     func(b []FlowBlock) { b[0].M = 1 },
		"width at exit": func(b []FlowBlock) { b[8].X = 1 },
		"interrupt":     func(b []FlowBlock) { b[1].Exit.Frame = InterruptFrame },
		"opaque":        func(b []FlowBlock) { b[3].Exit.Opaque = true },
		"jump":          func(b []FlowBlock) { b[1].Exit.Edges[0].Kind = FlowDispatch },
		"wrong PC":      func(b []FlowBlock) { b[2].Exit.Edges[0].PC++ },
		"external":      func(b []FlowBlock) { b[3].Exit.Edges[1].Target = -1 },
		"cursor wrap": func(b []FlowBlock) {
			r := b[0].Instructions[0][0].(Read)
			r.Seg.Offset = 0x1fff
			b[0].Instructions[0][0] = r
		},
		"observed read":        func(b []FlowBlock) { r := b[3].Instructions[2][0].(Read); r.SitePC = 1; b[3].Instructions[2][0] = r },
		"different right head": func(b []FlowBlock) { r := b[2].Instructions[2][0].(Read); r.Seg.Offset++; b[2].Instructions[2][0] = r },
		"additional write":     func(b []FlowBlock) { b[0].Instructions[0] = append(b[0].Instructions[0], Write{}) },
		"tie":                  func(b []FlowBlock) { b[3].Instructions[3][0] = CondBranch{C, 1} },
		"wrong key":            func(b []FlowBlock) { b[3].Instructions[2][1] = ReadReg{Y, Value{2}} },
		"lost flags":           func(b []FlowBlock) { b[0].Instructions[1][2] = SetNZ{Value{99}, 2} },
	} {
		t.Run(name, func(t *testing.T) {
			f := selectionFixture()
			change(f.Blocks)
			if _, ok := f.PrioritySelector(0); ok {
				t.Fatal("unsafe selector matched")
			}
		})
	}
}
