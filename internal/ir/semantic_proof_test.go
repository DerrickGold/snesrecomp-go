package ir

import "testing"

func TestLeafSummaryContract(t *testing.T) {
	ret := Return{Long: true}
	body := [][]Op{{ReadReg{Reg: A, Out: Value{1}}, Write{Seg: SegRef{Kind: Direct, Offset: 4}, Src: Value{1}, Width: 2}},
		{Read{Seg: SegRef{Kind: Direct, Offset: 4}, Out: Value{2}, Width: 2}, WriteReg{Reg: X, Src: Value{2}, Width: 2}, SetNZ{Src: Value{2}, Width: 2}}, {ret}}
	block := FlowBlock{PC: 1, Instructions: body, Exit: FlowExit{Return: &ret, Frame: CallerFrame}}
	check := func(b FlowBlock) *LeafSummary { return (RoutineFlow{Blocks: []FlowBlock{b}}).SummarizeLeaf() }
	s := check(block)
	if s == nil || !s.Long || s.Inputs != ChangedA|ChangedP || s.Outputs != ChangedX|ChangedN|ChangedZ|ChangedP ||
		s.Memory.Reads != 1 || s.Memory.Writes != 1 || len(s.Memory.Guards) != 1 {
		t.Fatalf("bad summary: %+v", s)
	}
	for _, modify := range []func(*FlowBlock){
		func(b *FlowBlock) { b.Exit.Opaque = true },
		func(b *FlowBlock) { b.Exit.Call = &Call{} },
		func(b *FlowBlock) { b.Exit.Edges = []FlowEdge{{Target: 0}} },
		func(b *FlowBlock) { b.Exit.Return = &Return{Interrupt: true} },
		func(b *FlowBlock) { b.Exit.Return = &Return{OwnFrameWord: true} },
		func(b *FlowBlock) { b.Instructions = [][]Op{{Pull{}}, {ret}} },
		func(b *FlowBlock) {
			b.Instructions = [][]Op{{Read{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x2100}, Width: 2}}, {ret}}
		},
		func(b *FlowBlock) {
			b.Instructions = [][]Op{{Read{Seg: SegRef{Kind: Direct}, SitePC: 1, Width: 2}}, {ret}}
		},
	} {
		b := block
		modify(&b)
		if check(b) != nil {
			t.Fatalf("admitted unsafe leaf: %+v", b)
		}
	}
}

func TestSemanticPairBindings(t *testing.T) {
	pair := func(base int, offset uint32) string {
		v := Value{base}
		_, key, _ := SemanticPair([]Op{ConstI{Value: offset, Width: 2, Out: v}, WriteReg{Reg: X, Src: v, Width: 2}}, []Op{IncReg{Reg: X, Delta: 1}})
		return key
	}
	if pair(1, 1) == "" || pair(1, 1) != pair(40, 90) {
		t.Fatal("literal values or temporary IDs split equivalent shapes")
	}
	if _, key, _ := SemanticPair([]Op{IncReg{Reg: X, Delta: 1}}, []Op{IncReg{Reg: Y, Delta: 1}}); key != "" {
		t.Fatal("unrelated pair")
	}
}

func TestForwardWRAM(t *testing.T) {
	x := X
	seq := func(seg SegRef, w int) [][]Op {
		return [][]Op{
			{ReadReg{Reg: A, Out: Value{1}}, Write{Seg: seg, Width: w, Src: Value{1}}},
			{Read{Seg: seg, Width: w, Out: Value{2}}, WriteReg{Reg: Y, Width: w, Src: Value{2}}, SetNZ{Src: Value{2}, Width: w}},
		}
	}
	for _, w := range []int{1, 2} {
		physical := seq(SegRef{Kind: WorkRAM, Offset: 0x10100}, w)
		ops, n := ForwardWRAM(physical, false)
		if n != 2 || len(ops) != 4 || ops[2].(WriteReg).Src.ID != 1 || ops[3].(SetNZ).Src.ID != 1 {
			t.Fatalf("bad store forwarding: %v", ops)
		}
		if _, ok := ops[1].(Write); !ok {
			t.Fatal("lost write")
		}
		if physical[1][1].(WriteReg).Src.ID != 2 {
			t.Fatal("mutated slow path")
		}
		read := seq(SegRef{Kind: WorkRAM}, w)
		read[0] = []Op{Read{Seg: SegRef{Kind: WorkRAM}, Width: w, Out: Value{1}}}
		if _, n := ForwardWRAM(read, false); n != 2 {
			t.Fatal("read reuse")
		}
	}
	direct := seq(SegRef{Kind: Direct, Offset: 8, Index: &x}, 1)
	if _, n := ForwardWRAM(direct, false); n > 0 {
		t.Fatal("unguarded direct page")
	}
	if _, n, m := GuardedForward(direct); n != 2 || len(m.Guards) != 1 {
		t.Fatal("guard missing")
	}
	for _, barrier := range [][]Op{
		{IncReg{Reg: X, Delta: 1}},
		{Read{Seg: SegRef{Kind: Direct}, Width: 1, Out: Value{5}, SitePC: 0x321}},
		{ConstI{Value: 2, Width: 1, Out: Value{3}}, Write{Seg: SegRef{Kind: Direct, Offset: 8}, Src: Value{3}, Width: 1}},
		{Call{}}, {Push{}}, {Return{}}, {CondBranch{}},
	} {
		if _, n, _ := GuardedForward([][]Op{direct[0], barrier, direct[1]}); n != 0 {
			t.Fatalf("crossed %v", barrier)
		}
	}
	direct[1][1] = WriteReg{Reg: Y, Width: 0, Src: Value{2}}
	if _, n, _ := GuardedForward(direct); n > 0 {
		t.Fatal("unmasked high byte")
	}
}
