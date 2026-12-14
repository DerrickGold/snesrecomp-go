package ir

import "testing"

func TestInterruptRegisterProgram(t *testing.T) {
	val := Value{ID: 1}
	other := Value{ID: 2}
	load := func() []Op {
		return []Op{Read{Seg: SegRef{Kind: Direct, Offset: 0x20}, Width: 1, Out: val}, WriteReg{Reg: A, Src: val}, SetNZ{Src: val, Width: 1}}
	}
	store := func(addr uint32) []Op {
		return []Op{ReadReg{Reg: A, Out: other}, Write{Seg: SegRef{Kind: AbsoluteBank, Offset: addr}, Src: other, Width: 1}}
	}
	z := func(addr uint32) []Op {
		return []Op{ConstI{Out: val, Width: 1}, Write{Seg: SegRef{Kind: AbsoluteBank, Offset: addr}, Src: val, Width: 1}}
	}
	// Fused and unfused inputs yield the same hardware writes.
	code := [][]Op{load(), store(0x4372), z(0x4373), z(0x210d), z(0x210d), store(0x420b)}
	p := PlanRegisterProgram(code, true, true)
	if p.Count != 5 || len(p.Writes) != 4 || !p.HasDMA || !p.Writes[0].Load.NZ {
		t.Fatalf("wrong span %#v", p)
	}
	fused := append(load(), Write{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x4372}, Width: 1, Src: val})
	if q := PlanRegisterProgram([][]Op{fused, z(0x4373)}, true, false); q.Count != 2 || q.Writes[0].Reg != A {
		t.Fatalf("fused %+v", q)
	}
	if PlanRegisterProgram(code, false, true).Count != 0 || PlanRegisterProgram(code[3:], false, true).Count != 2 ||
		PlanRegisterProgram(code[3:], true, false).Count != 0 {
		t.Fatal("independent passes or repeated latch")
	}
	badNZ := load()
	badNZ[2] = SetNZ{Width: 1, Src: other}
	badRead := load()
	badRead[0] = Read{Width: 1, SitePC: 0x9000, Seg: SegRef{Kind: AbsoluteBank, Offset: 5}, Out: val}
	broken := store(0x4302)
	broken[1] = Write{Width: 1, Seg: SegRef{Kind: AbsoluteBank, Offset: 0x4302}, Src: val}
	for _, test := range [][][]Op{{badNZ, store(0x4302), z(0x4303)}, {badRead, store(0x4302), z(0x4303)}, {load(), broken, z(0x4303)}, {load(), z(0x4302), z(0x4303)}} {
		if PlanRegisterProgram(test, true, true).Count != 0 {
			t.Fatalf("accepted broken chain %+v", test)
		}
	}
	for _, addr := range []uint32{0x2100, 0x2134, 0x2140, 0x2180, 0x4200, 0x4203, 0x420b, 0x420c, 0x430b, 0x4380, 0x14300} {
		if PlanRegisterProgram([][]Op{z(addr), z(addr), z(0x4300)}, true, true).Count != 0 {
			t.Errorf("unsafe port %#x", addr)
		}
	}
	x := X
	for _, addr := range []SegRef{{Kind: AbsoluteBank, Offset: 0x437a}, {Kind: AbsoluteBank, Offset: 0x420a}, {Kind: AbsoluteBank, Offset: 0x2133}, {Kind: AbsoluteBank, Offset: 0x4302, Index: &x}, {Kind: Direct, Offset: 0x4302}} {
		if programPort(Write{Seg: addr, Width: 2}) {
			t.Errorf("unsafe word %+v", addr)
		}
	}
	ldx := []Op{ConstI{Width: 1, Value: 4, Out: val}, WriteReg{Reg: X, Src: val}}
	stx := store(0x4301)
	stx[0] = ReadReg{Reg: X, Out: other}
	indexed := load()
	indexed[0] = Read{Width: 1, Seg: SegRef{Kind: AbsoluteBank, Index: &x}, Out: val}
	if PlanRegisterProgram([][]Op{ldx, stx, indexed, store(0x4302)}, true, true).Count != 0 {
		t.Fatal("indexed source checked before X changed")
	}
}

func TestInterruptClosure(t *testing.T) {
	set := InterruptClosure(map[uint32]InterruptRoot{0x100: HardwareVector}, map[uint32][]uint32{
		0x100: {0x200}, 0x200: {0x300, 0x400}, 0x300: {0x200}, 0x500: {0x400},
	})
	if len(set) != 4 || set[0x500] || !set[0x300] || !set[0x400] {
		t.Fatalf("wrong static descendants: %v", set)
	}
}
