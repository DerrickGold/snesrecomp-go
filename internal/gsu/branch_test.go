package gsu

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestStaticBranchGuards(t *testing.T) {
	image := make([]byte, 32768)
	// The slot replaces the flags on which BNE depends.
	copy(image, []byte{0xd4, 8, 4, 0xd5, 0x52, 1, 0, 0x53, 1})
	// The slot selects a non-default source and destination in both arms.
	copy(image[0x20:], []byte{8, 4, 0x22, 0x51, 1, 0, 0x52, 1})
	// A JMP and LOOP must capture the target before the slot changes it.
	copy(image[0x40:], []byte{0x98, 0xd8})
	copy(image[0x50:], []byte{0x3c, 0xdd})
	p, err := Compile(image, []uint32{0x8000, 0x8020, 0x8040, 0x8050}, 64)
	if err != nil {
		t.Fatal(err)
	}
	for _, pc := range []uint32{0x8000, 0x8020, 0x8040, 0x8050} {
		var body strings.Builder
		p.regions[pc].emit(&body)
		s := body.String()
		if pc >= 0x8040 {
			if !strings.Contains(s, "uint16_t next = ") || strings.Contains(s, "const bool taken") {
				t.Fatalf("lost dynamic transfer snapshot at %x\n%s", pc, s)
			}
			continue
		}
		if strings.Contains(s, "uint16_t next") || strings.Contains(s, "next ==") ||
			!strings.Contains(s, "if (taken && left >=") || !strings.Contains(s, "if (!taken && left >=") ||
			strings.Index(s, "taken ?") < strings.LastIndex(s, "goto ") {
			t.Fatalf("static branch still materializes a PC before linked edges at %x\n%s", pc, s)
		}
		if pc == 0x8000 && strings.Index(s, "const bool taken =") > strings.Index(s, "g->r[5] =") {
			t.Fatalf("slot executed before condition\n%s", s)
		}
	}
}

func TestStaticBranchDifferential(t *testing.T) {
	image := make([]byte, 65536)
	var roots []uint32
	// Use the ROM mapper for these synthetic LoROM banks. Choose a
	// branch PC whose arms also give CACHE different aligned addresses.
	put := func(pc uint32, code ...byte) {
		copy(image[(pc>>16)*32768+pc&32767:], code)
	}
	add := func(op, slot byte, prefix ...byte) {
		branch := uint32(0x800b + len(roots)*32)
		pc := branch - uint32(len(prefix))
		roots = append(roots, pc)
		put(pc, prefix...)
		put(branch, op, 5, slot, 0x51, 0xe6, 0, 0, 0x52, 0xd7)
	}
	for op := byte(5); op <= 15; op++ {
		add(op, 0x5f) // ADD R15 observes the selected PC and replaces flags.
	}
	add(8, 0x52, 0xbf)                  // FROM R15, ADD R2
	add(8, 0x12, 0x2f)                  // WITH R15, TO R2
	add(8, 0x31, 0xbf)                  // STW from the selected PC
	add(8, 0x5f, 0x1e)                  // ADD R15 to R14 invokes a ROM reader
	add(8, 0x92)                        // LINK
	add(8, 2)                           // CACHE
	add(8, 0xd2)                        // replace Z before the exit
	add(8, 0x22)                        // WITH in slot, specialized prefix joins
	add(8, 0x3d)                        // ALT1 in slot
	add(8, 0x4c)                        // PLOT in slot
	put(0x8300, 8, 1, 0x5f, 0x51, 0xe6) // coincident arms
	put(0x83e2, 0x52, 0xd7)
	put(0x83e8, 8, 0xf8, 0x5f, 0x51, 0xe6) // backward
	put(0x83fa, 8, 8, 0x5f, 0x51, 0xe6)    // target crosses a dispatch page
	put(0x8404, 0x52, 0xd7)
	put(0xfffc, 8, 4, 0x5f, 0) // target wraps in the bank
	put(2, 0x52, 0xd7)
	put(0x018480, 8, 5, 0x5f, 0x51, 0xe6, 0, 0, 0x52, 0xd7)
	put(0x8500, 0x98, 0xd8) // JMP R8, INC R8
	put(0x8510, 0x3c, 0xdd) // LOOP, INC R13
	put(0x8600, 0x52, 0xd7)
	roots = append(roots, 0x8300, 0x83e8, 0x83fa, 0xfffc, 0x018480, 0x8500, 0x8510, 0x8600)
	p, err := Compile(image, roots, 512)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	out.WriteString("#define SNESRECOMP_GSU_PROFILE 1\n")
	if err := p.Emit(&out); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(&out, "const uint32_t branch_entries[] = {")
	for _, pc := range roots {
		fmt.Fprintf(&out, "0x%x,\n", pc)
	}
	fmt.Fprintln(&out, "0};")
	checkProgram(t, out.Bytes(), "testdata/branch.c")
}
