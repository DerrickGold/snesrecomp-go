package gsu

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// GETB, INC R14, ALT1 GETBH, INC R14, STW, INC, LOOP, INC.
// The final four bytes can also run as a fill if R13 selects that site.
func wordStream() []byte {
	return []byte{0x2f, 0x1d, 0xef, 0xde, 0x3d, 0xef, 0xde, 0x31, 0xd1, 0x3c, 0xd1}
}

func compileWithStreams(data []byte, roots []uint32, limit int, hooks ...uint32) (*Program, error) {
	p, err := Compile(data, roots, limit, hooks...)
	if err == nil {
		p.EnableROMStreams()
	}
	return p, err
}

func TestROMStreamPlan(t *testing.T) {
	data := make([]byte, 32768)
	copy(data, wordStream())
	p, err := compileWithStreams(data, []uint32{0x8000}, 64)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Report.ROMStreams, []uint32{0x8002}) ||
		p.Report.StreamInstructions != 9 || p.Report.ROMPairs == 0 {
		t.Fatalf("stream, pair or fill recognition lost: %+v", p.Report)
	}
	var b strings.Builder
	p.regions[0x8002].emit(&b)
	for _, s := range []string{
		"left >= 18 && g->r[12] != 1 && g->r[13] == 0x8002",
		"sr_gsu_linear_rom_stream(g, bytes, trips * 2u)",
		"uint8_t stream_byte = g->romdr;", "g->romdr = stream_byte;",
		"sr_gsu_linear_rom_pair(g, 0,", "SR_GSU_PAIR_MERGE_HIGH",
	} {
		if !strings.Contains(b.String(), s) {
			t.Fatalf("missing %s\n%s", s, b.String())
		}
	}
}

func TestROMStreamExclusions(t *testing.T) {
	for _, tc := range []struct {
		name string
		ops  []byte
		hook uint32
	}{
		{"interior hook", []byte{0x52, 0x57}, 0x8005},
		{"replace counter", []byte{0x1c, 0x57}, 0},
		{"replace target", []byte{0x21, 0x1d}, 0},
		{"relatch", []byte{0xee}, 0},
		{"get into R14", []byte{0x1e, 0xef}, 0},
		{"move into R14", []byte{0x2e, 0xb5}, 0},
		{"RAMB", []byte{0x3e, 0xdf}, 0},
		{"ROMB", []byte{0x3f, 0xdf}, 0},
		{"PLOT", []byte{0x4c}, 0},
		{"early exit", []byte{0x09, 0x40, 0x01}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := make([]byte, 32768)
			code := append([]byte{0x2f, 0x1d, 0xef, 0xde}, tc.ops...)
			copy(data, append(code, 0x36, 0x3c, 0x01))
			hooks := []uint32{}
			if tc.hook != 0 {
				hooks = append(hooks, tc.hook)
			}
			p, err := compileWithStreams(data, []uint32{0x8000}, 64, hooks...)
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Report.ROMStreams) != 0 {
				t.Fatalf("unsafe stream: %+v", p.Report)
			}
		})
	}
	// DEC/BNE cannot count a compound decrement or a register that
	// LMULT implicitly modifies. The slot cannot change the count.
	for _, code := range [][]byte{
		{0xef, 0xde, 0xe6, 0xe6, 8, 0xfa, 1},
		{0xef, 0xde, 0x3d, 0x9f, 0xe4, 8, 0xf9, 1},
		{0xef, 0xde, 0xe6, 8, 0xfb, 0xd6},
		{0xef, 0xde, 0xe6, 8, 1, 1},
	} {
		data := make([]byte, 32768)
		copy(data, code)
		p, err := compileWithStreams(data, []uint32{0}, 64)
		if err != nil || len(p.Report.ROMStreams) != 0 {
			t.Fatalf("unsafe counted loop: %x", code)
		}
	}
}

func TestROMStreamDifferential(t *testing.T) {
	data := make([]byte, 32768)
	var entries, heads []uint32
	add := func(code []byte, offset uint32) {
		pc := uint32(0x8000 + 128*len(entries))
		copy(data[pc&32767:], code)
		entries = append(entries, pc)
		heads = append(heads, pc+offset)
	}
	add(wordStream(), 2)
	// Backwards BNE, scratch R13, R15 slot and mixed signed/byte GETBs.
	add([]byte{0x1d, 0xef, 0xde, 0x3e, 0xef, 0xde, 0x3f, 0xef, 0xde, 0x5d, 0x32, 0xe6, 8, 0xf2, 0x5f}, 0)
	// Raw LMULT, a fused Q15 and a read pair. Preserve SBK's address
	// across a region boundary. R14 and the old latch are distinct.
	wide := []byte{0x2f, 0x1d, 0x47, 0xd7, 0xd7, 0x47, 0x11, 0xef, 0xde, 0x3d, 0x9f, 0x9f, 0x15, 4}
	for i := 0; i < 7; i++ {
		wide = append(wide, 0x52, 0x4d, 0x3d, 0x61)
	}
	add(append(wide, 0x90, 0xbe, 0x52, 0xde, 0x3d, 0xef, 0xde, 0x3c, 0x5f), 2)
	// The final latch itself is in the slot. R0 is the DEC/BNE counter.
	add([]byte{0x15, 0xef, 0x25, 0x32, 0xe0, 8, 0xf9, 0xde}, 0)
	// A destination-selected stream with a fixed memory operand, carry
	// dependence across iterations, and an odd-addressed literal SBK.
	add([]byte{0x2f, 0x1d, 0x13, 0xef, 0xde, 0x3d, 0x53, 0x3e, 0xf0, 0xff, 0x7f, 0x3c, 0x90}, 2)
	p, err := compileWithStreams(data, append(entries, 0x83f0), 1024)
	if err != nil {
		t.Fatal(err)
	}
	var source bytes.Buffer
	source.WriteString("#define SNESRECOMP_GSU_PROFILE 1\n#define sr_gsu_linear_rom_stream fixture_stream\n")
	if err = p.Emit(&source); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(&source, "const unsigned streams[][5] = {")
	for _, pc := range heads {
		r := p.regions[pc]
		if r == nil || r.stream == nil {
			t.Fatalf("missing stream at %x, got %+v", pc, p.Report)
		}
		s := r.stream
		count := 0
		if s.loop {
			count = 1
		}
		fmt.Fprintf(&source, "{0x%x,%d,%d,%d,%d},\n", pc, s.steps, s.reads, s.counter, count)
	}
	fmt.Fprintln(&source, "{0,0,0,0,0}};")
	checkProgram(t, source.Bytes(), "testdata/rom_stream.c")
}
