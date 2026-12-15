package regions

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestProductDominance(t *testing.T) {
	set := func(addr uint32) []ir.Op {
		return []ir.Op{ir.Write{Width: 1, Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: addr}}}
	}
	get := func(addr uint32) []ir.Op {
		return []ir.Op{ir.Read{Width: 1, Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: addr}}}
	}
	p := StatePlan{Algorithm: &AlgorithmPlan{Math: true}, Addresses: &AddressPlan{ops: map[addressSite]Access{}}, Blocks: []StateNode{
		{Next: 1, Taken: 2, Branch: &ir.CondBranch{Flag: ir.C}},
		{Next: 3, Body: [][]ir.Op{set(0x4202), set(0x4203)}},
		{Next: 3, Body: [][]ir.Op{set(0x4202), set(0x4203)}},
		{Next: 0, Taken: Leave, Branch: &ir.CondBranch{Flag: ir.N}, Body: [][]ir.Op{get(0x4216), get(0x4217)}},
	}}
	for i, b := range p.Blocks {
		for j := range b.Body {
			p.Addresses.ops[addressSite{i, j, 0}] = Access{Hardware: true}
		}
	}
	if !p.localProducts() {
		t.Fatal("lost complete pairs through a join and loop")
	}
	for _, body := range [][][]ir.Op{nil, {set(0x4203)}, {set(0x4202)}, {set(0x4202), get(0x4214)}} {
		p.Blocks[2].Body = body
		if p.localProducts() {
			t.Fatalf("accepted incomplete product %v", body)
		}
	}
	p.Blocks[2].Next = Leave
	p.Blocks[2].Body = nil
	if !p.localProducts() {
		t.Fatal("clean side exit must leave hardware untouched")
	}
	p.Blocks[2].Body = [][]ir.Op{set(0x4202)}
	if p.localProducts() {
		t.Fatal("uncommitted latch on exit")
	}
}

func TestAlgorithmStatusAndBankChecks(t *testing.T) {
	for _, v := range []ir.Op{ir.SepFlags{Mask: 8}, ir.RepFlags{Mask: 4}, ir.SepFlags{Mask: 0x40}, ir.RepFlags{Mask: 0x80}} {
		if _, _, ok := algorithmInstruction([]ir.Op{v}, 1, 1); ok {
			t.Fatalf("untracked flag mask %+v", v)
		}
	}
	e, x, ok := algorithmInstruction([]ir.Op{ir.RepFlags{Mask: 0x31}}, 1, 1)
	if !ok || e.NextM != 0 || x != 0 {
		t.Fatal("M/X and carry update declined")
	}
	g := Graph{}
	index := ir.Y
	for _, test := range []struct {
		addr  uint32
		width int
		ok    bool
	}{
		{0x1eff, 1, true}, {0x1eff, 2, true}, {0x1f00, 1, true}, {0x1f00, 2, false}, {0x1f01, 1, false}, {0x4202, 1, false}, {0x8000, 2, true}, {0xff00, 1, true}, {0xff00, 2, false}} {
		p := &StatePlan{Algorithm: &AlgorithmPlan{}, Traversal: &TraversalPlan{}, Addresses: &AddressPlan{ops: make(map[addressSite]Access)}, Blocks: []StateNode{{
			XWidths: []uint8{1}, Body: [][]ir.Op{{ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: test.addr, Index: &index}, Width: test.width}}},
		}}}
		if g.algorithmWindows(p) != test.ok {
			t.Errorf("window %+v", test)
		}
	}
}

func TestIndexProofMixedWidthStack(t *testing.T) {
	word, narrow := uint8(0), uint8(1)
	pushed := []ir.Op{ir.PushReg{Reg: ir.X, StaticX: &word}}
	pulled := []ir.Op{ir.PullReg{Reg: ir.X, StaticX: &narrow}}
	low := []ir.Op{ir.PullReg{Reg: ir.A, StaticM: &narrow}}
	for _, discard := range []bool{false, true} {
		f := indexFacts{}
		depth := 0
		f.step(pushed, &depth)
		if discard {
			f.step(low, &depth)
		}
		f.step(pulled, &depth)
		if (f.changed&ir.ChangedX != 0) != discard {
			t.Fatalf("low byte discarded=%v depth=%d changed=%x", discard, depth, f.changed)
		}
	}
}
