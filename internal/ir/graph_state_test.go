package ir

import "testing"

func TestGraphStatePropagatesBeyondDeadConsumers(t *testing.T) {
	v := Value{ID: 1}
	set := func(reg Reg) []Op {
		return []Op{ConstI{1, 2, v}, WriteReg{Reg: reg, Width: 2, Src: v}}
	}
	copyReg := func(src, dst Reg) []Op {
		return []Op{ReadReg{Reg: src, Out: v}, WriteReg{Reg: dst, Width: 2, Src: v}}
	}
	f := RoutineFlow{Blocks: []FlowBlock{
		{PC: 1, Instructions: [][]Op{set(X)}},
		{PC: 2, Instructions: [][]Op{copyReg(X, Y)}},
		{PC: 3, Instructions: [][]Op{copyReg(Y, A)}},
		{PC: 4, Instructions: [][]Op{set(X), set(Y), set(A), {Return{}}}},
	}}
	for i := 0; i < 3; i++ {
		f.Blocks[i].Exit.Edges = []FlowEdge{{Kind: FlowNext, Target: i + 1, PC: uint32(i + 2)}}
	}
	if f.PruneState(nil, false)[0][0].Changed {
		t.Fatal("first round ignored a use")
	}
	edits, facts := f.EliminateState(nil, nil)
	for i := 0; i < 3; i++ {
		if len(edits[i]) != 1 || !edits[i][0].Changed || len(edits[i][0].Ops) != 0 ||
			facts[i].Erased != 1 || facts[i].Cross != 1 || (facts[i].Cascade != 0) != (i != 2) {
			t.Fatalf("block %d: %+v, %+v", i, edits[i], facts[i])
		}
		if len(f.Blocks[i].Instructions[0]) != 2 {
			t.Fatal("mutated borrowed IR")
		}
	}
	if facts[0].In&(ChangedA|ChangedX|ChangedY) != 0 || facts[3].Out != stateAll || len(edits[3]) != 0 {
		t.Fatal(facts)
	}
	for _, stop := range [][]Op{nil, {Call{}}, {Stop{}}, {SepFlags{Mask: 32}}, {struct{}{}}, {Read{Seg: SegRef{Kind: Direct}, Width: 1, Out: v}}} {
		f.Blocks[2].Instructions = [][]Op{stop, copyReg(Y, A)}
		edits, facts = f.EliminateState(nil, nil)
		if len(edits[0]) != 0 || len(edits[1]) != 0 || facts[2].In != stateAll || !edits[2][1].Changed {
			t.Fatalf("observer %v: %+v, %+v", stop, edits, facts)
		}
	}
}

func TestGraphStatePreservesBranchAndPolicy(t *testing.T) {
	f := compareFlow()
	edits, _ := f.EliminateState(nil, nil)
	if len(edits[0]) != 1 || edits[0][0].Ops[2].(Alu).Omit != ChangedN|ChangedZ {
		t.Fatal(edits)
	}
	edits, stats := f.EliminateState(nil, func(int, int, []Op) bool { return false })
	if len(edits[0]) != 0 || stats[0].Removed != 0 {
		t.Fatal("bypassed template policy")
	}
	edits, stats = f.EliminateState([]bool{false, true, false, false}, nil)
	if len(edits[0]) != 0 || stats[1].In != stateAll || stats[1].Out != stateAll {
		t.Fatal("crossed a hook")
	}
	f.Blocks[0].Exit.Edges[1].Target = -1
	edits, _ = f.EliminateState(nil, nil)
	if len(edits[0]) != 0 {
		t.Fatal("crossed an unresolved edge")
	}
	if a, b := f.EliminateState([]bool{}, nil); a != nil || b != nil {
		t.Fatal("invalid boundary list accepted")
	}
}

func TestGraphStateCycle(t *testing.T) {
	f := RoutineFlow{Blocks: []FlowBlock{
		{PC: 1, Instructions: [][]Op{{SetFlag{Flag: C, Value: 1}}, {CondBranch{Flag: ZF}}}, Exit: FlowExit{Edges: []FlowEdge{
			{Kind: FlowNext, Target: 1, PC: 2}, {Kind: FlowTaken, Target: 0, PC: 1},
		}}},
		{PC: 2, Instructions: [][]Op{{SetFlag{Flag: C}}, {Return{}}}},
	}}
	_, facts := f.EliminateState(nil, nil)
	if facts[0].Erased != 1 || facts[0].In&ChangedZ == 0 {
		t.Fatal(facts)
	}
	f.Blocks[0].Instructions[1] = []Op{CondBranch{Flag: C}}
	_, facts = f.EliminateState(nil, nil)
	if facts[0].Erased != 0 {
		t.Fatal("lost the carry used by the backedge")
	}
}

// X is initially needed by the following copy. The copy dies in the
// first round, making X dead only after folding the now empty block.
func stateCascadeFlow(src Op) RoutineFlow {
	v := Value{1}
	return RoutineFlow{Blocks: []FlowBlock{
		{PC: 1, Instructions: [][]Op{{src, WriteReg{Reg: X, Src: v, Width: 2}, SetNZ{v, 2}}}, Exit: FlowExit{Edges: []FlowEdge{{Kind: FlowNext, Target: 1, PC: 2}}}},
		{PC: 2, Instructions: [][]Op{{ReadReg{X, v}, WriteReg{Reg: Y, Src: v, Width: 2}}}, Exit: FlowExit{Edges: []FlowEdge{{Kind: FlowNext, Target: 2, PC: 3}}}},
		{PC: 3, Instructions: [][]Op{{ConstI{0, 2, v}, WriteReg{Reg: X, Src: v, Width: 2}, SetNZ{v, 2}}, {ConstI{0, 2, v}, WriteReg{Reg: Y, Src: v, Width: 2}}, {Return{}}}},
	}}
}

func TestOptimizeStateTracksFirstAndCascade(t *testing.T) {
	f := stateCascadeFlow(ConstI{1, 2, Value{1}})
	once := f.PruneStateOnce(nil, true, nil)
	if edit := once[0][0]; !edit.First || edit.Cascade || len(edit.Ops) != 2 || !once[1][0].First || len(once[1][0].Ops) != 0 {
		t.Fatal(once)
	}
	edits, facts := f.OptimizeState(nil, true, nil)
	first, copyEdit := edits[0][0], edits[1][0]
	if !first.First || !first.Cascade || !first.Cross || len(first.Ops) != 0 || !copyEdit.First || copyEdit.Cascade || len(copyEdit.Ops) != 0 {
		t.Fatal(edits)
	}
	if s := facts[0]; s.Removed != 4 || s.Cross != 4 || s.Cascade != 1 || s.Erased != 1 {
		t.Fatalf("counted intermediate forms twice: %+v", s)
	}
	if len(f.Blocks[0].Instructions[0]) != 3 || len(f.Blocks[1].Instructions[0]) != 2 {
		t.Fatal("mutated borrowed operations")
	}
	f.Blocks[1].Instructions = nil
	edits, facts = f.OptimizeState(nil, false, nil)
	if len(edits[0]) != 0 || facts[1].In != stateAll {
		t.Fatal("treated an unknown empty block as a proven erasure")
	}
}

func TestOptimizeStateRejectsNewTemplateWithoutLosingFirst(t *testing.T) {
	f := stateCascadeFlow(Read{Seg: SegRef{Kind: WorkRAM}, Width: 2, Out: Value{1}})
	var seen []int
	edits, facts := f.OptimizeState(nil, true, func(i, j int, ops []Op) bool {
		if i != 0 || j != 0 {
			t.Fatalf("lost source slot: %d/%d", i, j)
		}
		seen = append(seen, len(ops))
		return len(ops) == 2
	})
	if len(seen) != 2 || seen[0] != 2 || seen[1] != 1 {
		t.Fatalf("expected reconsideration after consumer removal: %v", seen)
	}
	if edit := edits[0][0]; len(edit.Ops) != 2 || !edit.First || edit.Cascade || facts[0].Removed != 3 || facts[0].Cascade != 0 {
		t.Fatal(edits, facts)
	}
}

func TestOptimizeStatePriceAndTemplateAreIndependent(t *testing.T) {
	f := compareFlow()
	f.Blocks[0].Instructions[1] = []Op{CondBranch{Flag: ZF}}
	allow := func(int, int, []Op) bool { return true }
	edits, facts := f.OptimizeState(nil, true, allow)
	if edit := edits[0][0]; !edit.Rejected || edit.Changed || facts[0].Removed != 0 {
		t.Fatal(edits, facts)
	}
	edits, facts = f.OptimizeState(nil, false, allow)
	if edit := edits[0][0]; edit.Rejected || !edit.First || edit.Cascade || facts[0].Removed != 1 {
		t.Fatal(edits, facts)
	}
	once := f.PruneStateOnce(nil, false, func(int, int, []Op) bool { return false })
	if edit := once[0][0]; edit.Changed || edit.First || edit.Ops[2].(Alu).Omit != 0 {
		t.Fatal(once)
	}
}
