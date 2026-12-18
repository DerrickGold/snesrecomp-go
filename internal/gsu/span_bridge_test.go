package gsu

import (
	"bytes"
	"testing"
)

func TestSpanBridgeDifferential(t *testing.T) {
	rom := make([]byte, 32768)
	// INC R4, BNE past span, INC R5 in the slot. The selected LOOP
	// may be self-directed or use a different runtime R13. ADC after
	// the span consumes the carry preserved across all iterations.
	copy(rom, []byte{0xd4, 8, 3, 0xd5, 0x3c, 0x4c, 0x3d, 0x51, 0xd3})
	copy(rom[0x40:], []byte{0xe7, 0xd8})
	p, err := Compile(rom, []uint32{0x8000, 0x8040}, 32)
	if err != nil {
		t.Fatal(err)
	}
	if r := p.regions[0x8004]; r == nil || r.plotResumeCount != 3 {
		t.Fatal("no credit-guarded span continuation")
	}
	var out bytes.Buffer
	out.WriteString("#define SNESRECOMP_GSU_PROFILE 1\n")
	if err := p.Emit(&out); err != nil {
		t.Fatal(err)
	}
	checkProgram(t, out.Bytes(), "testdata/span_bridge.c")
}

func TestSpanBridgeBarriers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		head  uint32
		after []byte
		hook  uint32
	}{
		{"hooked head", 0x8002, []byte{0xd2, 0xd3}, 0x8002},
		{"hooked slot", 0x8002, []byte{0xd2, 0xd3}, 0x8003},
		{"hooked continuation", 0x8002, []byte{0xd2, 0xd3}, 0x8004},
		{"other dispatch page", 0x83fe, []byte{0xd2, 0xd3}, 0},
		{"another span", 0x8002, []byte{0x3c, 0x4c}, 0},
		{"fill", 0x8002, []byte{0x31, 0xd1, 0x3c, 0xd1}, 0},
		{"uncompiled successor", 0x8002, []byte{0}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rom := make([]byte, 32768)
			copy(rom[tc.head-0x8002:], append([]byte{0xd1, 0xd2, 0x3c, 0x4c}, tc.after...))
			var hooks []uint32
			if tc.hook != 0 {
				hooks = append(hooks, tc.hook)
			}
			roots := []uint32{tc.head - 2, tc.head}
			if tc.head == 0x83fe {
				// A single split can now move. Force a genuine cut at
				// this location by making all four alignments tie.
				for pc := uint32(0x80fe); pc < tc.head; pc += 256 {
					copy(rom[pc-0x8002:], rom[tc.head-0x8002:tc.head-0x8002+6])
					roots = append(roots, pc-2, pc)
				}
			}
			p, err := Compile(rom, roots, 64, hooks...)
			if err != nil {
				t.Fatal(err)
			}
			if tc.head == 0x83fe && p.dispatch(tc.head) == p.dispatch(tc.head+2) {
				t.Fatal("expected a split span")
			}
			if r := p.regions[tc.head]; r != nil && r.plotResumeCount != 0 {
				t.Fatal("bridged an unsafe span")
			}
		})
	}
}
