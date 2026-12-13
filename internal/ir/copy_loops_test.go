package ir

import "testing"

func TestClassifyCopyLoop(t *testing.T) {
	x, y := X, Y
	for _, width := range []int{1, 2} {
		for _, delta := range []int{-1, 1} {
			v := Value{ID: 1}
			load := []Op{Read{Seg: SegRef{Kind: Long, Index: &x}, Width: width, Out: v}, WriteReg{Reg: A, Src: v}, SetNZ{Src: v, Width: width}}
			store := []Op{ReadReg{Reg: A, Out: v}, Write{Seg: SegRef{Kind: AbsoluteBank, Index: &y}, Width: width, Src: v}}
			steps := [][]Op{}
			for i := 0; i < width; i++ {
				steps = append(steps, []Op{IncReg{Reg: X, Delta: delta}}, []Op{IncReg{Reg: Y, Delta: delta}})
			}
			steps = append(steps, []Op{CondBranch{Flag: ZF}})
			flow := RoutineFlow{Blocks: []FlowBlock{
				{PC: 1, Instructions: [][]Op{load, store}, Exit: FlowExit{Edges: []FlowEdge{{Kind: FlowNext, Target: 1}}}},
				{PC: 2, Instructions: steps, Exit: FlowExit{Edges: []FlowEdge{{Kind: FlowNext, Target: 2}, {Kind: FlowTaken, Target: 0}}}},
				{PC: 3},
			}}
			check := func(shape string) {
				t.Helper()
				got, ok := ClassifyCopyLoop(flow, 1)
				if ok != (shape != "") || got.Shape != shape || (ok && (got.Header != 1 || got.Width != width)) {
					t.Fatalf("wanted %q, got %+v %t", shape, got, ok)
				}
			}
			check("unit-stride")
			flow.Blocks[0].Exit.Opaque = true
			check("")
			flow.Blocks[0].Exit.Opaque = false
			flow.Blocks[0].Exit.Call = &Call{}
			check("")
			flow.Blocks[0].Exit.Call = nil
			for _, hazard := range []Op{Stop{Wait: true}, Write{}, Read{}, SepFlags{}, IncReg{Reg: A, Delta: 1}, Call{}} {
				flow.Blocks[0].Instructions = [][]Op{load, {hazard}, store}
				check("")
			}
			flow.Blocks[0].Instructions = [][]Op{load, store}
			store[1] = Write{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x2118}, Src: v, Width: width}
			check("fixed-or-port")
			store[1] = Write{Seg: SegRef{Kind: AbsoluteBank, Index: &y}, Src: v, Width: 3 - width}
			check("")
		}
	}
}

func TestCopyLoopAfterRegisterFusion(t *testing.T) {
	x := X
	v := Value{ID: 1}
	seg := SegRef{Kind: AbsoluteBank, Index: &x}
	load := []Op{Read{Seg: seg, Width: 2, Out: v}, WriteReg{Reg: A, Src: v}, SetNZ{Src: v, Width: 2}}
	dst := seg
	dst.Offset = 0x0400
	store := []Op{ReadReg{Reg: A, Out: v}, Write{Seg: dst, Width: 2, Src: v}}
	branch := []Op{CondBranch{Flag: ZF}}
	f := RoutineFlow{Blocks: []FlowBlock{
		{PC: 2, Exit: FlowExit{Edges: []FlowEdge{{Kind: FlowNext, Target: 1}, {Kind: FlowTaken, Target: 0}}}},
		{PC: 3},
	}}
	for _, delta := range []int{-1, 1} {
		inc := []Op{IncReg{Reg: X, Delta: delta}}
		back := []Op{IncReg{Reg: X, Delta: -delta}}
		for _, tc := range []struct {
			steps [][]Op
			shape string
		}{
			{[][]Op{inc, inc}, "unit-stride"},
			{[][]Op{inc, inc, inc, inc}, "strided"},
			{[][]Op{inc, inc, inc, inc, inc, inc, inc, inc}, "strided"},
			{[][]Op{inc, back}, "fixed-or-port"},
		} {
			f.Blocks[0].Instructions = append(append([][]Op{load, store}, tc.steps...), branch)
			before, ok := ClassifyCopyLoop(f, 0)
			steps := TuneBlock(tc.steps)
			if !ok || len(steps) != 1 || before.Shape != tc.shape {
				t.Fatalf("input %v: %+v", tc.steps, before)
			}
			f.Blocks[0].Instructions = [][]Op{load, store, steps[0].Ops, branch}
			after, ok := ClassifyCopyLoop(f, 0)
			if !ok || before != after {
				t.Fatalf("fusion changed copy classification: %+v -> %+v", before, after)
			}
		}
	}
	for _, invalid := range []IncReg{{Reg: A, Delta: 2}, {Reg: X, Delta: maxIncrementDelta + 1}, {Reg: X, Delta: -maxIncrementDelta - 1}} {
		f.Blocks[0].Instructions = [][]Op{load, store, {invalid}, branch}
		if _, ok := ClassifyCopyLoop(f, 0); ok {
			t.Fatalf("accepted %+v", invalid)
		}
	}
}
