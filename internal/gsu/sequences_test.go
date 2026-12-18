package gsu

import (
	"bytes"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// A fill sequence spans STW, INC, LOOP, INC. Even the last INC executes
// on every iteration. Marking any member must preserve all hook offers.
func TestFillLoopRecognition(t *testing.T) {
	rom := make([]byte, 32768)
	copy(rom[0xfe:], []byte{0x31, 0xd1, 0x3c, 0xd1})
	copy(rom[0x200:], []byte{0x30, 0xd0, 0x3c, 0xd0}) // R0 is the value as well as the pointer.
	copy(rom[0x210:], []byte{0x31, 0xd2, 0x3c, 0xd1}) // INC changes a different register.
	copy(rom[0x220:], []byte{0x31, 0xd1, 0x3c, 0xd2}) // Delay slot changes a different register.
	rom[0x7ffe], rom[0x7fff], rom[0], rom[1] = 0x3b, 0xdb, 0x3c, 0xdb
	roots := []uint32{0x80fe, 0x8200, 0x8210, 0x8220, 0xfffe}
	for index := range 6 {
		var hooks, want []uint32
		if index < 5 {
			hooks = []uint32{advance(0x80fe, index), advance(0xfffe, index)}
		}
		if index >= 4 { // Marking only the exit or leaving the loops unmarked.
			want = []uint32{0x80fe, 0xfffe}
		}
		p, err := Compile(rom, roots, 32, hooks...)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(p.Report.FillLoops, want) {
			t.Fatalf("hooks %x: got %x, want %x", hooks, p.Report.FillLoops, want)
		}
		var out bytes.Buffer
		if err := p.Emit(&out); err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(out.String(), "fx_fill_loop("); got != len(want) {
			t.Fatalf("hooks %x: emitted %d fill loops, want %d", hooks, got, len(want))
		}
	}
}

// Scalar-equivalent output alone would also pass with all optimizations
// disabled. Check the proof at the first arithmetic operation in each region.
func TestRegionArithmeticFlags(t *testing.T) {
	for _, test := range []struct {
		name string
		code []byte
		want flagSet
	}{
		{"dead add", []byte{0x51, 0x62}, 0},
		{"carry into rotate", []byte{0x51, 0x04, 0x62}, flagC},
		{"carry into adc after inc", []byte{0x51, 0xd4, 0x3d, 0x52}, flagC},
		{"carry and overflow outlive inc", []byte{0x51, 0xd4}, flagC | flagV},
		{"overflow outlives shift", []byte{0x51, 0x03}, flagV},
		{"zero before delay slot", []byte{0x51, 0x08, 4, 0x62}, flagSZ},
		{"signed branch before slot", []byte{0x51, 0x06, 4, 0x62}, flagSZ | flagV},
		{"carry before delay slot", []byte{0x51, 0x0c, 4, 0x62}, flagC},
		{"slot reads carry", []byte{0x51, 0x3d, 0x05, 4, 0x62}, flagC},
		{"bank change ends block", []byte{0x51, 0x3f, 0xdf, 0x62}, flagAll},
	} {
		t.Run(test.name, func(t *testing.T) {
			rom := make([]byte, 32768)
			copy(rom, test.code)
			p, err := Compile(rom, []uint32{0x8000}, 32)
			if err != nil {
				t.Fatal(err)
			}
			r := p.regions[0x8000]
			if r == nil {
				t.Fatal("missing native arithmetic region")
			}
			if got := r.ops[0].live; got != test.want {
				t.Fatalf("flags required by successors: got %03b, want %03b", got, test.want)
			}
		})
	}
}

// Build a synthetic LoROM with no external assets. Every decoded label is
// also tested as an entry, including the middle of an optimized sequence.
func TestSequenceDifferential(t *testing.T) {
	rom := make([]byte, 65536)
	var roots []uint32
	add := func(pc uint32, code ...byte) {
		roots = append(roots, pc)
		for n, v := range code {
			rom[(pc>>16)*32768+((pc+uint32(n))&32767)] = v
		}
	}
	// Branch slots with a redirected operand fetch, coincident target,
	// chained branch, skipped hook, and LJMP within and across a page.
	add(0x8010, 5, 6, 0xf4, 0x11, 0x22, 0, 0, 0, 0x8e, 0x71, 0xd4)
	add(0x8030, 5, 1, 0xd4, 0x01, 0x01, 0xd5)
	add(0x8050, 5, 4, 5, 1, 0, 0, 2, 0xd4, 0, 0xd6)
	add(0x8070, 0x3d, 0x98, 0xd1, 0xd3)
	add(0x80fe, 0x3d, 0x98, 0xd2)
	add(0x018020, 0xd7, 0xbe, 0x10, 0x51)
	add(0x8120, 0x3e, 0x3d, 0x2a, 0x12, 0xb6, 0x11, 0x59, 0x14, 0x64, 0xd0, 0xe4)
	add(0x8140, 0x1e, 0x40, 0xde, 0xef, 0x3f, 0xdf, 0x1e, 0x55, 0x90)
	// The first multiply here publishes R0. In the next fixture the
	// following multiply instead consumes its intermediate local value.
	add(0x8150, 0xb3, 0x9f, 0x14, 4, 0x12, 0x51, 0x3c, 0x4c)
	add(0x8160, 0xb3, 0x9f, 0x14, 4, 0x9f, 4, 0x3c, 0x4c, 0x3d, 0x4c)
	add(0x8180, 0xb3, 0x11, 0x52, 1, 1, 0x13, 0x40, 0x24, 0xb5, 0x36)
	add(0x81fe, 0x3d, 0xf3, 0x11, 0x12, 0x23, 0xb5, 0x35, 0x44)
	add(0x01fffe, 0x34, 0xd4, 0x3c, 0xd4) // bank wrap
	for r := byte(0); r < 12; r++ {
		add(0x8300+uint32(8*r), 0x30+r, 0xd0+r, 0x3c, 0xd0+r)
	}
	add(0x83a0, 0x31, 0xd1, 0x3c, 0xd1) // with an interior hook
	add(0x83fe, 0x32, 0xd2, 0x3c, 0xd2) // page crossing
	add(0x8420, 0x33, 0xd3, 0x3c, 0xd4) // different delay-slot register
	// R15 is the prefetched address, including when a slot sees a branch
	// target. Signed-byte and COLOR consumers must explicitly narrow it.
	add(0x8440, 0xbf, 0x95, 0xbf, 0x4e, 0xbf, 0x8f, 0xbf, 0x4d, 0xbf, 0x3d, 0x4e)
	add(0x8460, 0xbf, 0x14, 0x08, 4, 0x54, 0xd1, 0xd2, 0xd3, 0xd5)
	add(0x8480, 0x3d, 0x3e, 0x08, 4, 0x63, 0xd1, 0xe1, 0x42, 0x90)
	add(0x84a0, 0x2f, 0x1b, 0x2f, 0x1e, 0x35, 0x05, 3, 0x92, 0xd3, 0x40, 0xde)
	add(0x84c0, 0x3d, 0x14, 0x9f, 0x24, 0xbf, 0x3f, 0x6f, 0xd3, 0xd3, 0x09, 2, 0x4c)
	add(0x84e0, 0xb5, 0x1e, 0x4f, 0xde, 0xde, 0x3d, 0x6f, 0x3d, 0x5f, 0xc0)
	// Counted loop with an inlined delay slot, bank changes before
	// a latch, and indirect dispatch via GETB and LDW into R15.
	add(0x8500, 0xac, 7, 0x2f, 0x1d, 0x13, 0x42, 0xd2, 0xd2, 0x3c, 0xd4, 0x11, 0x51)
	add(0x8520, 0x3f, 0xdf, 0xde, 0xef, 0x1f, 0x4a, 1)
	add(0x8540, 0x1f, 0xef, 0xde)
	add(0x8560, 0x3f, 0x1f, 0xef, 0xd2)
	add(0x8580, 0x3d, 0x1f, 0x4a, 0x13)
	add(0x85a0, 0xa0, 0x78, 0x3f, 0xdf, 0xde, 0xde, 0x4c)
	add(0x85fa, 0xac, 7, 0x2f, 0x1d, 0xd2, 0xd2, 0x3c, 0xd4, 0x11, 0x51)
	// These aligned roots also run with explicit boundary operands in sequences.c.
	// Results may outlive their flags. R14 writes still trigger a latch, while
	// a CMP selected with TO R14 must leave both register and latch alone.
	add(0x8700, 0x51, 0x62, 0x53, 0x64)
	add(0x8710, 0x1e, 0x51, 0x13, 0xef, 0x1e, 0x62, 0x14, 0xef, 0x3f, 0x63, 0x55)
	add(0x8720, 0x1e, 0x3f, 0x61, 0x3d, 0x52, 0x63)
	// Carry feeds ADC, SBC and rotates across operations with partial writes.
	add(0x8730, 0x3f, 0x61, 0xd4, 0x3d, 0x52, 0x3d, 0x63)
	add(0x8740, 0x51, 0xd4, 0x04, 0x3d, 0x62, 0x97, 0x53)
	add(0x8750, 0x51, 0x24, 0xb2, 0x3d, 0x53, 0x3d, 0x64)
	add(0x8760, 0x51, 0x13, 0x41, 0xd2, 0x3a, 0x3d, 0x61)
	add(0x8770, 0x3f, 0x5f, 0x3e, 0x6f, 0x3d, 0x61, 0x3f, 0x6e)
	// V survives a shift or FMULT/TO/ROL. ALT1 can also feed a delayed ADC.
	add(0x8780, 0x51, 0x03, 0x0f, 3, 0x62, 0xd3, 0, 0xe3)
	add(0x8790, 0x51, 0x9f, 0x13, 0x04, 0x0e, 3, 0x62, 0xd3, 0, 0xe3)
	add(0x87a0, 0x61, 0x3d, 0x0d, 3, 0x52, 0xd3, 0, 0xe3)
	add(0x87b0, 0x51, 0x52, 0x53, 0x54) // hook observes the second ADD's flags
	// Every conditional branch samples flags before its delay slot changes
	// them. INC in the second series replaces only S/Z. R3 records the path.
	for branch := byte(6); branch <= 15; branch++ {
		offset := uint32(branch-6) * 16
		add(0x8800+offset, 0x3f, 0x61, branch, 3, 0x52, 0xd3, 0, 0xe3)
		add(0x8900+offset, 0x51, 0xd4, branch, 3, 0x62, 0xd3, 0, 0xe3)
	}
	// Keep a Q15 pair across the former 16-op boundary. Two ordered
	// word transfers and post-increments precede a branch with a slot.
	add(0x8a00, 0x47, 0xd7, 0xd7, 0x11, 0x53, 0x47, 0xd7, 0xd7, 0x12, 0x5b,
		0x47, 0xd7, 0xd7, 0x56, 0xb1, 0x9f, 0x14, 0x04,
		0x38, 0xd8, 0xd8, 0x47, 0xd7, 0xd7, 0x38, 0xd8, 0xd8, 0x51, 0x54, 0x62, 0x08, 3, 0x52, 0xd3, 0, 0xe3)
	// Carry a selector out of a branch slot. Exercise both targets, an
	// alternate clean entry, prefix chains, memory and short slices.
	add(0x8b00, 0x08, 5, 0x27, 0x51, 0xd8, 0, 0, 0x52, 0xd9, 0)
	add(0x8b20, 0x05, 1, 0xbf, 0x3e, 0x55, 0x3a, 0xda, 0)
	add(0x8b40, 0x05, 1, 0x3e, 0xa8, 0x4a, 0x56, 0)
	add(0x8b60, 0x05, 1, 0x3d, 0x53, 0x0c, 2, 1, 0)
	// Direct flag forwarding with both live and dead exits. The delay slot
	// may overwrite a source. Every partial budget still needs exact SFR.
	for branch := byte(8); branch <= 13; branch++ {
		off := uint32(branch-8) * 16
		add(0x8c00+off, 0x3f, 0x62, branch, 4, 0x12, 0x51, 1, 0, 0x53, 1)
		add(0x8d00+off, 0x3d, 0x51, branch, 4, 1, 0x62, 1, 0, 0x3d, 0x53, 1)
		add(0x8e00+off, 0xd2, branch, 4, 1, 0x52, 1, 0, 0xe2, 1)
	}
	// Explicit transfer to the WITH slot of a different branch.
	// Its direct entry sees a clean selector, independent of the branch.
	add(0x8b80, 0x08, 5, 0x26, 0x51, 0x28, 0x52, 0x3c, 0xda, 0)
	add(0x8ba0, 0xff, 0x82, 0x8b, 1, 0)
	add(0x8f00, 0x3f, 0x62, 8, 4, 1, 0x53, 1, 0, 0x61, 1)
	add(0x8f20, 0x51, 8, 4, 0xd2, 0x53, 1, 0, 0xe2, 1)
	add(0x8f40, 0x61, 13, 4, 0x21, 0x53, 1, 0, 0x61, 1)
	// Local destinations, including multiplier aliases, byte sign, MOVES
	// overflow, LINK, RAM address post-increments and implicit clobbers.
	add(0x8f60, 0x16, 0x51, 0x9f, 0x13, 0x04, 0x36, 0x56, 0xd6, 0xd3, 0x41)
	add(0x8f80, 0x9f, 0x04, 0x51, 0x9f, 0x16, 0x04, 0x9f, 0x04, 0x56, 0xd6)
	add(0x8fa0, 0x51, 0xc0, 0x9e, 0x3d, 0x04, 0x51, 0x21, 0xb0, 0xd1, 0x92, 0x3b, 0x93)
	add(0x8fc0, 0x42, 0x31, 0xd1, 0xd1, 0xd2, 0xd2, 0x42, 0x31, 0xd1, 0xd1, 0xd2, 0xd2, 0x42, 0x90)
	add(0x8fe0, 0x51, 0x12, 0x53, 0x1e, 0x54, 0xef, 0xde, 0x3d, 0xef, 0x32, 0xd2, 0x51)
	for op := range 256 {
		add(0x9000+uint32(8*op), byte(op), 2, 0, 0xd1)
	}

	rng := rand.New(rand.NewSource(175))
	// Mix register and memory consumers with runs of source, destination
	// and ALT prefixes. Omit explicit branches to exercise long blocks.
	for n := range 16 {
		var code []byte
		for len(code) < 96 {
			op := byte(0x10 + rng.Intn(240))
			if op == 0x3c || op >= 0x98 && op <= 0x9d || op == 0xaf || op == 0xff {
				continue
			}
			code = append(code, op)
			for j := 1; j < length(op); j++ {
				code = append(code, byte(rng.Intn(256)))
			}
		}
		add(0xa000+uint32(128*n), code...)
	}
	prog, err := Compile(rom, roots, 4096, 0x8032, 0x8182, 0x8183, 0x83a2, 0x87b2)
	if err != nil {
		t.Fatal(err)
	}
	if r := prog.regions[0x8a00]; r == nil || r.count != 32 || !r.delayed ||
		!slices.ContainsFunc(r.ops, func(o nativeOp) bool { return o.q15 }) {
		t.Fatal("expected one 32-instruction region with Q15 fusion and branch slot")
	}
	var out bytes.Buffer
	if err := prog.Emit(&out); err != nil {
		t.Fatal(err)
	}

	for _, pc := range []uint32{0x8508, 0x8525, 0x8541, 0x8562, 0x8582} {
		if !slices.Contains(prog.Report.IndirectSites, pc) {
			t.Fatalf("missing indirect transfer at %06x", pc)
		}
	}
	if prog.slices[0x8a00] == nil || prog.slices[0x8a00].count > 8 ||
		prog.Report.SliceRegions == 0 {
		t.Fatal("missing short-budget paths for long sequence")
	}
	for addr, r := range prog.slices {
		if r.count < 2 || r.count > 8 || r.ops[0].pc != addr {
			t.Fatalf("invalid short-budget path at %x", addr)
		}
		if base := prog.regions[addr]; base != nil && (base.count <= r.count || r.linked) {
			t.Fatalf("duplicate or conflicting region at %x", addr)
		}
	}
	if prog.Report.PrefixEdges < 5 || !strings.Contains(out.String(), "goto joined_") {
		t.Fatalf("missing selector links: %d", prog.Report.PrefixEdges)
	}
	if prog.Report.DirectEdges == 0 || prog.Report.RegionInstructions == 0 ||
		!strings.Contains(out.String(), "fx_q15_registers(g, g->r[3], 4);") ||
		!strings.Contains(out.String(), "product = sr_product16(g->r[3], g->r[6])") ||
		!strings.Contains(out.String(), "g->r[4] = (uint16_t)(sr_product_q15(product))") {
		t.Fatal("expected linked native blocks including fused Q15")
	}

	// The test oracle issues every op separately. The fixture supplies
	// independent arithmetic. Other ops share the scalar semantics.
	fmt.Fprintln(&out, "const uint8_t test_rom[65536] = {")
	for i, v := range rom {
		if v != 0 {
			fmt.Fprintf(&out, "[%d]=%d,\n", i, v)
		}
	}
	fmt.Fprintln(&out, "};\nconst uint8_t test_labels[131072] = {")
	for _, i := range prog.code {
		kind := 1
		if i.hook {
			kind = 2
		}
		fmt.Fprintf(&out, "[%d]=%d,\n", i.pc, kind)
	}
	fmt.Fprintln(&out, "};\nvoid scalar_op(SrGsu *g, unsigned op, uint16_t arg) { switch (op) {")
	for op := range 256 {
		if op >= 0x50 && op < 0x70 {
			continue // handled by scalar_arithmetic in the C fixture
		}
		body, clear := (instruction{op: byte(op)}).operation()
		fmt.Fprintf(&out, "case %d: { %s ", op, body)
		if clear {
			fmt.Fprint(&out, "fx_clear(g); ")
		}
		fmt.Fprintln(&out, "break; }")
	}
	fmt.Fprintln(&out, "} }")
	t.Logf("Testing %d entry points with %d native regions and %d delayed exits", prog.Report.Instructions, prog.Report.Regions, prog.Report.DelayedExits)
	checkProgram(t, out.Bytes(), "testdata/sequences.c")
}
