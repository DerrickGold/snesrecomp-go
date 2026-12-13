package ir

import (
	"reflect"
	"testing"
)

// Dead stores hide the read from the original five-instruction forwarding
// window. The second pass can see it across the unconditionally owned edge.
func TestSharedCallFixedPoint(t *testing.T) {
	v := Value{1}
	seg := SegRef{Kind: WorkRAM, Offset: 0x140}
	var body [][]Op
	body = append(body, []Op{ReadReg{Reg: X, Out: v}, Write{Seg: seg, Width: 2, Src: v}})
	for i := 0; i < 5; i++ {
		body = append(body, []Op{ConstI{Value: uint32(i), Width: 2, Out: v}, WriteReg{Reg: A, Width: 2, Src: v}})
	}
	tail := [][]Op{{Read{Seg: seg, Width: 2, Out: v}, WriteReg{Reg: Y, Width: 2, Src: v}}}
	s := &LeafSummary{Graph: &LeafGraph{Nodes: []LeafNode{{Body: body, Next: 1}, {Body: tail, Next: LeafReturn}}}}
	if len(s.ForwardProofReads().Graph.Nodes[1].Body) != 1 {
		t.Fatal("read already visible")
	}
	a := s.RefineCall()
	if len(a.Graph.Nodes[0].Body) != 1 || len(a.Graph.Nodes[1].Body) != 0 {
		t.Fatalf("iteration missed forwarding: %+v", a.Graph)
	}
	ops := a.Graph.Nodes[0].Body[0]
	if len(ops) != 5 || ops[4].(WriteReg).Src != ops[0].(ReadReg).Out || ops[2].(ConstI).Value != 4 {
		t.Fatalf("wrong temporary or write: %+v", ops)
	}
	if !reflect.DeepEqual(a, a.RefineCall()) {
		t.Fatal("not a fixed point")
	}
	if len(s.Graph.Nodes[0].Body) != 6 || len(s.Graph.Nodes[1].Body) != 1 {
		t.Fatal("mutated original")
	}
	s.Graph.Nodes[0].Push = &ReturnImage{}
	if len(s.RefineCall().Graph.Nodes[1].Body) != 1 {
		t.Fatal("forwarded across a guest push")
	}
}

func TestSharedCallLiveness(t *testing.T) {
	set := func(value int) [][]Op { return [][]Op{{SetFlag{Flag: C, Value: value}}} }
	s := &LeafSummary{Graph: &LeafGraph{Nodes: []LeafNode{
		{Body: set(1), Branch: &CondBranch{Flag: ZF}, Next: 1, Taken: 2},
		{Body: set(0), Next: LeafReturn},
		{Body: set(0), Next: LeafReturn},
	}}}
	if len(s.RefineCall().Graph.Nodes[0].Body) != 0 {
		t.Fatal("overwritten on both paths")
	}
	s.Graph.Nodes[0].Branch.Flag = C
	if len(s.RefineCall().Graph.Nodes[0].Body) == 0 {
		t.Fatal("branch flag lost")
	}
	s.Graph.Nodes[0].Branch.Flag = ZF
	s.Graph.Nodes[2].Body = nil
	if len(s.RefineCall().Graph.Nodes[0].Body) == 0 {
		t.Fatal("missing state on second exit")
	}
	s.Graph.Nodes[2].Body = set(0)
	s.Graph.Nodes[0].Body = append(set(1), []Op{SepFlags{Mask: 0x10}})
	if len(s.RefineCall().Graph.Nodes[0].Body) != 2 {
		t.Fatal("crossed status barrier")
	}
	s.Graph.Nodes[0].Body = set(1)
	s.Graph.Nodes[0].Branch = nil
	s.Graph.Nodes[0].Repeat = 4
	if len(s.RefineCall().Graph.Nodes[0].Body) == 0 {
		t.Fatal("crossed iteration boundary")
	}
}

func TestSharedCallOperands(t *testing.T) {
	// Two variable columns are correlated modulo the guest scalar width.
	rows := []CallOperands{{10, 2, 0xffffffff, 7}, {10, 4, 1, 5}, {10, 6, 3, 6}}
	plan := PlanCallColumns(rows)
	if !reflect.DeepEqual(plan.Varying, []int{1, 3}) {
		t.Fatalf("wrong payload %+v", plan)
	}
	for _, r := range rows {
		for i, f := range plan.Fields {
			value := f.Base
			if f.Index >= 0 {
				value += r[plan.Varying[f.Index]]
			}
			if value != r[i] {
				t.Fatal("column reconstruction", i, r)
			}
		}
	}
}
