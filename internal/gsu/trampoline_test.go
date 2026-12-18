package gsu

import (
	"bytes"
	"slices"
	"testing"
)

func TestByteJumpTables(t *testing.T) {
	rom := make([]byte, 65536)
	var roots []uint32
	add := func(pc uint32, data ...byte) {
		roots = append(roots, pc)
		copy(rom[(pc>>16)*32768+pc%32768:], data)
	}
	// Independent tables in two banks. Include a destination hook,
	// a hooked transfer, a hooked delay slot and a non-NOP delay slot.
	add(0, 0xff, 0x20, 0x85, 1, 0xff, 0x40, 0x85, 1)
	add(0x8300, 0x1f, 0xef, 0xde)
	add(0x10021, 0xff, 0x20, 0x86, 1, 0xff, 0x40, 0x86, 1, 0xff, 0x60, 0x86, 1,
		0xff, 0x80, 0x86, 1, 0xff, 0xa0, 0x86, 1, 0xff, 0xc0, 0x86, 0xd4)
	add(0x18300, 0x1f, 0xef, 0xde)    // INC R14 replaces ROMDR after the byte transfer
	add(0x18320, 0x1f, 0xef, 0x3e)    // ALT2 changes the target IWT to SM
	add(0x18340, 0x3d, 0x1f, 0xef, 1) // GETBH can reach the full bank
	add(0x18360, 0x1f, 0xef, 0x24)    // WITH in the slot
	add(0x18380, 0x1f, 0xef, 0x5f)    // ADD R15 consumes the original prefetch
	add(0x183a0, 1, 1, 1, 1, 1, 1, 1, 1, 0x1f, 0xef, 0xde)
	add(0x183c0, 0x1f, 0xef, 0xde)
	p, err := Compile(rom, roots, 128, 0x1002d, 0x10034, 0x18660, 0x183c2)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Report.JumpTables, []uint32{0, 0x10021}) || p.Report.JumpEntries != 5 || p.Report.JumpChecks != 5 {
		t.Fatalf("jump report does not reflect regions and slices: %+v", p.Report)
	}
	if len(p.jumpTables) != 2 || p.jumpTables[0].start != 0 ||
		!slices.Equal(p.jumpTables[0].targets, []uint16{0x8520, 0x8540}) ||
		p.jumpTables[1].start != 0x10021 || !slices.Equal(p.jumpTables[1].targets, []uint16{0x8620, 0x8640, 0x8660}) {
		t.Fatalf("wrong table selection: %+v", p.jumpTables)
	}
	for _, pc := range []uint32{0x18300, 0x18380, 0x183a0} {
		if r := p.regions[pc]; r == nil || r.table != p.jumpTables[1] {
			t.Fatalf("missing byte table at %06x", pc)
		}
	}
	if r := p.slices[0x183a8]; r == nil || r.table != p.jumpTables[1] {
		t.Fatal("missing byte table on a scheduling slice")
	}
	for _, pc := range []uint32{0x18320, 0x18340, 0x18360, 0x183c0} {
		if r := p.regions[pc]; r != nil && r.table != nil {
			t.Fatalf("unsafe byte table at %06x", pc)
		}
	}
	var out bytes.Buffer
	out.WriteString("#define SNESRECOMP_GSU_PROFILE 1\n")
	if err := p.Emit(&out); err != nil {
		t.Fatal(err)
	}
	checkProgram(t, out.Bytes(), "testdata/trampoline.c")
}

func TestByteJumpTableBarriers(t *testing.T) {
	for _, hooks := range [][]uint32{nil, {0xff}, {0x102}, {0x1802}} {
		rom := make([]byte, 32768)
		// IWT at the last byte of the range has its operands and slot
		// outside that range. A further IWT cannot be reached by GETB.
		copy(rom[0xfb:], []byte{0xff, 0x80, 0, 1, 0xff, 0xc0, 0, 1, 0xff, 0xe0, 0, 1})
		copy(rom[0x1800:], []byte{0x1f, 0xef, 1})
		p, err := Compile(rom, []uint32{0xfb, 0x1800}, 32, hooks...)
		if err != nil {
			t.Fatal(err)
		}
		if hooks == nil {
			if len(p.jumpTables) != 1 || len(p.jumpTables[0].targets) != 2 {
				t.Fatal("incorrect byte-range limit")
			}
		} else if len(p.jumpTables) != 0 {
			t.Fatalf("unusable table retained with hook %x", hooks)
		}
	}
}
