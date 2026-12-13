package ir

import "testing"

func TestWRAMGatherStopsBeforeUnsafeInstruction(t *testing.T) {
	x := X
	v := Value{1}
	fetch := []Op{Read{Seg: SegRef{Kind: DPIndirect, Offset: 0xfe, Index: &x}, Width: 2, Out: v}, WriteReg{Reg: A, Src: v}}
	store := []Op{ReadReg{Reg: A, Out: v}, Write{Seg: SegRef{Kind: Direct, Offset: 0xff, Index: &x}, Width: 2, Src: v}}
	prefix := [][]Op{fetch, store, fetch, store}
	p, ok := PlanWRAMGather(prefix)
	if !ok || p.MaxD != 0x1e00 || !p.FullBank || p.LowBank || p.Count != 4 {
		t.Fatalf("wrong guard %+v", p)
	}
	for _, stop := range []Op{
		Read{Seg: SegRef{Kind: Direct}, Width: 1, SitePC: 1},
		Read{Seg: SegRef{Kind: Direct, AddressParameter: &Parameter{}}, Width: 1},
		Read{Seg: SegRef{Kind: AbsoluteBank, Offset: 0xff00, Index: &x}, Width: 2},
		Write{Seg: SegRef{Kind: DPIndirect}, Width: 1},
		RepFlags{Mask: 0x10}, SepFlags{Mask: 0x30}, WriteReg{Reg: X, Width: 2},
		WriteReg{Reg: D}, SetFlag{Flag: C, Value: 2}, SetFlag{Flag: I}, CondBranch{},
	} {
		got, ok := PlanWRAMGather(append(prefix, []Op{stop}))
		if !ok || got != p {
			t.Errorf("extended through %#v: %+v", stop, got)
		}
	}
	if _, ok := PlanWRAMGather(prefix[:3]); ok {
		t.Fatal("accepted a single store")
	}
}

func TestWRAMGatherMultiplierProvenance(t *testing.T) {
	write := func(off uint32, w int) []Op {
		return []Op{Write{Seg: SegRef{Kind: AbsoluteBank, Offset: off}, Width: w}}
	}
	read := func(off uint32, w int) []Op {
		return []Op{Read{Seg: SegRef{Kind: AbsoluteBank, Offset: off}, Width: w}}
	}
	sequence := [][]Op{write(0x4202, 1), write(0x4203, 1), read(0x4216, 2)}
	p, ok := PlanWRAMGather(append(sequence, read(0x4217, 2)))
	if !ok || !p.LowBank || p.FullBank || p.Count != 3 || p.Math != 3 {
		t.Fatalf("bad product guard %+v", p)
	}
	for _, bad := range [][][]Op{
		{write(0x4203, 1), read(0x4216, 1), read(0x4217, 1)},
		{write(0x4202, 1), read(0x4216, 2), write(0x4203, 1)},
		{write(0x4202, 2), write(0x4206, 1), read(0x4216, 2)},
		{write(0x4202, 2), write(0x4203, 2), read(0x4216, 1)},
	} {
		if p, ok := PlanWRAMGather(bad); ok {
			t.Errorf("unsafe math accepted %+v", p)
		}
	}
}

func TestWRAMGatherFusedDirectPage(t *testing.T) {
	x := X
	v := Value{1}
	read := []Op{Read{Seg: SegRef{Kind: Direct, Index: &x, Offset: 7}, Width: 1, Out: v}, WriteReg{Reg: A, Src: v}}
	block := [][]Op{
		read, {ShiftRun{Kind: ASL, Width: 1, Count: 2}},
		{IncReg{Reg: X, Delta: 2}}, read, {IncReg{Reg: X, Delta: -1}}, read,
	}
	p, ok := PlanWRAMGather(block)
	if !ok || p.Count != len(block) || p.DirectOps != 3 || p.MaxD != 0x2000-7-255-1 || p.LowBank || p.FullBank {
		t.Fatalf("lost direct run or misclassified indexed bound %+v", p)
	}
	block[4] = []Op{struct{ Unknown int }{}}
	if _, ok := PlanWRAMGather(block); ok {
		t.Fatal("unknown operation did not split direct-page group")
	}
}
