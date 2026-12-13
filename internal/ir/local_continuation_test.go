package ir

import (
	"reflect"
	"testing"
)

func TestLocalContinuationSparseExits(t *testing.T) {
	for m := range uint8(2) {
		for x := range uint8(2) {
			f := decisionFixture(m, x)
			// A three-field N/Z update is distinct from the two live mirrors.
			f.Blocks[0].Instructions = append(f.Blocks[0].Instructions[:1], f.Blocks[0].Instructions[2])
			r := f.Blocks[1].Instructions[0][0].(Read)
			r.Seg.Offset = 0x40
			f.Blocks[1].Instructions[0][0] = r
			regions := f.LocalContinuations()
			if len(regions) != 1 || len(regions[0].Commit) != 2 || len(f.WRAMRegions()) > 0 {
				t.Fatal("read-only chain policy")
			}
			v := regions[0]
			const root = ChangedN | ChangedZ | ChangedP | ChangedA
			if v.Commit[0] != (ContinuationCommit{0, root}) || v.Commit[1] != (ContinuationCommit{root, root | ChangedC}) {
				t.Fatalf("bad commits: %+v", v.Commit)
			}
			want := []WRAMGuard{{Direct: true, Limit: 0x2000 - uint32(r.Width) - 0x40}}
			if !reflect.DeepEqual(v.Blocks[0].Guards, want) || len(v.Blocks[1].Guards) != 0 {
				t.Fatalf("bad hoist: %+v", v.Blocks)
			}
			if !reflect.DeepEqual(regions, f.LocalContinuations()) {
				t.Fatal("optimizer modified the flow")
			}
		}
	}
}

func TestContinuationJoinGuards(t *testing.T) {
	// Only one arm modifies X. An address after the join must use the new
	// X on that arm. DB can still be checked at the common dominator.
	f := decisionFixture(0, 0)
	edge := func(n int, k EdgeKind) FlowEdge { return FlowEdge{Kind: k, Target: n, PC: f.Blocks[n].PC} }
	f.Blocks[0].Exit.Edges = []FlowEdge{edge(1, FlowNext), edge(2, FlowTaken)}
	f.Blocks[1].Instructions = [][]Op{{IncReg{X, 1}}, {Goto{}}}
	f.Blocks[1].Exit.Edges = []FlowEdge{edge(2, FlowJump)}
	ix := X
	f.Blocks[2].Instructions = [][]Op{{Read{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x10, Index: &ix}, Width: 2, Out: Value{1}}}}
	f.Blocks[2].Exit.Edges = []FlowEdge{edge(3, FlowNext)}
	r := f.LocalContinuations()[0]
	if len(r.Nodes) != 3 || !r.Commit[2].Before.Has(X) || r.Commit[2].Before.Has(Y) || !r.Blocks[0].CheckDB ||
		r.Blocks[2].CheckDB || len(r.Blocks[2].Guards) != 1 || r.Blocks[2].Guards[0].Index != X {
		t.Fatalf("bad join: %+v", r)
	}
}

func TestContinuationStraightPath(t *testing.T) {
	f := decisionFixture(1, 1)
	for i := 0; i < 2; i++ {
		b := &f.Blocks[i]
		b.Instructions = b.Instructions[:len(b.Instructions)-1]
		b.Exit.Edges = b.Exit.Edges[:1]
	}
	// Two reads plus a compare, with neither a store nor a conditional.
	f.Blocks[0].Instructions = f.Blocks[0].Instructions[:1]
	paths := f.LocalContinuations()
	if len(paths) != 1 || paths[0].Cycle || paths[0].Instructions != 3 || len(paths[0].Nodes) != 2 || len(f.WRAMRegions()) != 0 {
		t.Fatalf("expected a short acyclic path: %+v", paths)
	}
}

func TestContinuationLoopCommit(t *testing.T) {
	f := storeFixture()
	r := f.LocalContinuations()[0]
	if !r.Cycle || !r.Commit[0].Before.Has(X) || r.Commit[0].Before != r.Commit[0].After {
		t.Fatalf("failed loop guard could lose the prior iteration: %+v", r)
	}
}

func TestContinuationBarriers(t *testing.T) {
	for _, alter := range []func(*FlowBlock){
		func(b *FlowBlock) { b.Exit.Opaque = true },
		func(b *FlowBlock) { b.Exit.Frame = CalleeFrame },
		func(b *FlowBlock) { b.Exit.Call = &Call{} },
		func(b *FlowBlock) { b.Exit.Return = &Return{} },
		func(b *FlowBlock) { b.Exit.Edges[0].PC++ },
		func(b *FlowBlock) { b.Exit.Edges[0].M = 1 },
		func(b *FlowBlock) { b.Exit.Edges[0].Target = -1 },
		func(b *FlowBlock) {
			b.Instructions[0][0] = Read{Seg: SegRef{Kind: Direct}, Width: 2, SitePC: 42, Out: Value{1}}
		},
		func(b *FlowBlock) {
			b.Instructions[0][0] = Read{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x1fff}, Width: 2, Out: Value{1}}
		},
		func(b *FlowBlock) {
			b.Instructions[0][0] = Read{Seg: SegRef{Kind: DPIndirect}, Width: 2, Out: Value{1}}
		},
		func(b *FlowBlock) { b.Instructions[0] = []Op{Stop{Wait: true}} },
	} {
		f := decisionFixture(0, 0)
		alter(&f.Blocks[1])
		if r := f.LocalContinuations(); len(r) != 0 {
			t.Fatalf("crossed unsafe successor: %+v", r)
		}
	}
}

func TestContinuationChanges(t *testing.T) {
	const nz = ChangedN | ChangedZ
	for _, test := range []struct {
		op   Op
		mask ContinuationState
	}{
		{SetFlag{C, 1}, ChangedC | ChangedP}, {BitTest{ZOnly: true}, ChangedZ}, {BitTest{}, nz | ChangedV},
		{Transfer{A, Y}, nz | ChangedP | ChangedY}, {IncMem{}, nz}, {Shift{}, nz | ChangedC},
		{Alu{Kind: Xor}, nz}, {Alu{Kind: Sub}, nz | ChangedC | ChangedV}, {WriteReg{Reg: X}, ChangedX},
	} {
		if got, ok := continuationChanges([][]Op{{test.op}}); !ok || got != test.mask {
			t.Fatalf("%T: %x", test.op, got)
		}
	}
	for _, op := range []Op{Call{}, WriteReg{Reg: P}, Transfer{A, P}, IncReg{Reg: P}, SetFlag{Flag: A}} {
		if _, ok := continuationChanges([][]Op{{op}}); ok {
			t.Fatalf("untracked side effect %+v", op)
		}
	}
}
