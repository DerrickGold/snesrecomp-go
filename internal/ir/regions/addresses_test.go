package regions

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestRegionAddressJoin(t *testing.T) {
	x := ir.X
	read := func(off uint32, width int) []ir.Op {
		return []ir.Op{ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: off, Index: &x}, Width: width}}
	}
	// DFS order puts the join ahead of the second predecessor.
	p := StatePlan{CheckDB: true, Outputs: ir.ChangedX, Blocks: []StateNode{
		{Branch: &ir.CondBranch{}, Next: 1, Taken: 3},
		{Body: [][]ir.Op{read(8, 2)}, Next: 2},
		{Body: [][]ir.Op{read(4, 1), read(4, 2), {ir.IncReg{Reg: ir.X, Delta: 1}}, read(0, 1)}, Next: 0},
		{Body: [][]ir.Op{read(3, 2)}, Next: 2},
	}}
	p.PlanAddresses()
	a := p.Addresses
	if a.NoRetry || a.Remaining != 4 || !a.Access(2, 0, 0).Covered || a.Access(2, 1, 0).Covered || a.Access(2, 3, 0).Covered {
		t.Fatalf("weak predecessor, width or register kill lost: %+v", a)
	}
	// A failed speculative arm does not create a proof on the next trip.
	p.Blocks[3].Body = nil
	p.PlanAddresses()
	if p.Addresses.Access(2, 0, 0).Covered {
		t.Fatal("inherited a check from a different path")
	}
}

func TestAddressProofAcrossCalls(t *testing.T) {
	x := ir.X
	index := ir.SegRef{Kind: ir.Direct, Index: &x, Offset: 6}
	load := []ir.Op{ir.Read{Seg: index, Width: 2}}
	p := StatePlan{StackBytes: 4, Outputs: ir.ChangedX, Blocks: []StateNode{
		{Body: [][]ir.Op{load}, Next: 1, CallBytes: 2},
		{Body: [][]ir.Op{load}, Next: 2, CallBytes: 2},
		{Body: [][]ir.Op{load}, Next: 3, Return: true},
		{Body: [][]ir.Op{load}, Next: 4, Return: true},
		{Body: [][]ir.Op{load}, Next: Leave},
	}}
	p.PlanAddresses()
	if a := p.Addresses; !a.IndependentPB || a.Remaining != 1 || a.NoRetry {
		t.Fatal(a)
	}
	wide := uint8(0)
	p.Blocks[2].Body = append(p.Blocks[2].Body, []ir.Op{ir.PullReg{Reg: ir.X, StaticX: &wide}})
	p.PlanAddresses()
	if a := p.Addresses; a.Remaining != 2 || a.Access(3, 0, 0).Covered {
		t.Fatal(a)
	}
	p.Blocks[1].CallBytes = 3
	p.PlanAddresses()
	if p.Addresses.IndependentPB {
		t.Fatal("JSL requires the incoming program bank")
	}
	p.Blocks[1].CallBytes = 2
	p.Exits = []StateExit{{Key: ir.HandlerKey{Address: 0x018000}}}
	p.PlanAddresses()
	if p.Addresses.IndependentPB {
		t.Fatal("cross-bank exit")
	}
}

func TestRegionAddressPointer(t *testing.T) {
	pointer := ir.SegRef{Kind: ir.DPIndirect, Offset: 0x20}
	p := StatePlan{CheckDB: true, Blocks: []StateNode{{
		Body: [][]ir.Op{
			{ir.Read{Seg: pointer, Width: 1}},
			{ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Offset: 0x20}, Width: 2}},
			{ir.Read{Seg: pointer, Width: 1}},
		}, Next: Leave,
	}}}
	p.PlanAddresses()
	a := p.Addresses
	if a.NoRetry || a.Checks != 5 || a.Remaining != 2 || len(a.Entry) != 1 || a.Entry[0].End != 0x22 {
		t.Fatal(a)
	}
	for _, i := range []int{0, 2} {
		if op := a.Access(0, i, 0); !op.Pointer || op.Covered || op.BusRead {
			t.Fatal(op)
		}
	}
}

func TestRegionAddressClosedWindow(t *testing.T) {
	y := ir.Y
	ref := ir.SegRef{Kind: ir.AbsoluteBank, Index: &y, Offset: 3}
	p := StatePlan{CheckDB: true, Blocks: []StateNode{
		{Body: [][]ir.Op{{ir.Read{Seg: ref, Width: 2}}}, Next: 1, Branch: &ir.CondBranch{}, Taken: Leave},
		{Body: [][]ir.Op{{ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: &y}, Width: 1}}}, Next: 0},
	}}
	p.PlanAddresses()
	a := p.Addresses
	if !a.NoRetry || len(a.Entry) != 1 || a.Remaining != 0 || a.Entry[0] != (AddressWindow{Index: y, End: 5, ReadOnlyROM: true}) ||
		!a.Access(1, 0, 0).BusRead {
		t.Fatal(a)
	}
	p.Blocks[1].Body = append(p.Blocks[1].Body, []ir.Op{ir.Write{Seg: ref, Width: 1}})
	p.PlanAddresses()
	if a = p.Addresses; !a.NoRetry || a.Entry[0].ReadOnlyROM || a.Access(0, 0, 0).BusRead {
		t.Fatal(a)
	}
	p.Blocks[1].Next = Retry
	p.PlanAddresses()
	if a = p.Addresses; a.NoRetry || !a.WideUndo || a.Access(0, 0, 0).BusRead {
		t.Fatal(a)
	}
}
