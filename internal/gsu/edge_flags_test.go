package gsu

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestExitFlagProof(t *testing.T) {
	tests := []struct {
		name     string
		code     []byte
		bits     flagSet
		deferred int
		local    bool
	}{
		{"sum, both exits kill", []byte{0x52, 8, 4, 1, 0x51, 1, 0, 0x62, 1}, flagAll, 2, true},
		{"carry, one exit reads", []byte{0x62, 13, 4, 1, 0x52, 1, 0, 0x3d, 0x53, 1}, flagAll, 1, true},
		{"loop, fallthrough kills", []byte{0x3c, 1, 0x51, 1}, flagSZ, 1, false},
		{"inc, carry untouched", []byte{0xd2, 13, 4, 1, 0x52, 1, 0, 0xe1, 1}, flagSZ, 2, false},
		{"slot updates flags", []byte{0x52, 8, 4, 0xd2, 0x53, 1, 0, 0xd4, 1}, flagSZ, 2, true},
		{"successor reads carry", []byte{0x62, 5, 1, 1, 0x3d, 0x51, 1}, 0, 0, false},
		{"only partial kill", []byte{0x62, 5, 1, 1, 0xd2, 1}, 0, 0, false},
		{"ROM latch observes exit", []byte{0x52, 8, 4, 0xde, 0x53, 1, 0, 0xd4, 1}, 0, 0, false},
		{"ROM latch before kill", []byte{0x62, 5, 1, 1, 0xde, 0x52, 1}, 0, 0, false},
		{"ROMB before kill", []byte{0x51, 0x3f, 0xdf, 0x52, 1}, 0, 0, false},
		{"test overflow", []byte{0x62, 14, 1, 1, 0x52, 1}, flagAll, 1, true},
		{"signed sub", []byte{0x62, 7, 1, 1, 0x52, 1}, flagAll, 1, true},
		{"MOVES sign and overflow", []byte{0x20, 0xb1, 6, 1, 1, 0x52, 1}, flagSZ | flagV, 1, true},
		{"MOVES overflow live", []byte{0x20, 0xb1, 11, 1, 1, 0xd3, 1}, 0, 0, false},
		{"HIB byte sign", []byte{0xc0, 11, 1, 1, 0x52, 1}, flagSZ, 1, true},
		{"LOB signed test uses prior V", []byte{0x9e, 7, 1, 1, 0x52, 1}, flagSZ, 1, true},
		{"test before overwriting slot without links", []byte{0xe6, 8, 1, 0xd1}, 0, 0, true},
		{"MOVES to ROM latch", []byte{0x2e, 0xb1, 8, 1, 1, 0x52, 1}, 0, 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rom := make([]byte, 32768)
			copy(rom, tc.code)
			p, err := Compile(rom, []uint32{0x8000}, 32)
			if err != nil {
				t.Fatal(err)
			}
			r := p.regions[0x8000]
			if r == nil {
				t.Fatal("missing region")
			}
			count, local := 0, false
			for _, edge := range r.edges {
				if edge.skipFlags {
					count++
				}
			}
			for _, o := range r.ops {
				local = local || o.localTest
			}
			if r.late != tc.bits || count != tc.deferred || local != tc.local {
				t.Fatalf("flags=%d, deferred=%d, direct test=%v", r.late, count, local)
			}
			var body bytes.Buffer
			r.emit(&body)
			if tc.bits != 0 {
				s := body.String()
				publish := "fx_sz(g, pending_value)"
				if r.lateSource == byteFlags {
					publish = "fx_sz8(g, pending_value)"
				} else if tc.bits == flagAll {
					publish = "fx_sum16(g, pending_x"
				}
				jump := strings.Index(s, "goto block_")
				if jump < 0 || strings.Index(s, publish) < jump || !strings.Contains(s, "pending_value") {
					t.Fatal(s)
				}
			}
		})
	}
}

func TestExitFlagCredit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		code   []byte
		credit int
	}{
		{"partial then full kill", []byte{0x51, 5, 1, 1, 0xd4, 5, 1, 1, 0x52, 1}, 5},
		{"both arms kill", []byte{0xd3, 5, 1, 1, 13, 4, 1, 0x52, 1, 0, 1, 1, 0xd4}, 5},
		{"only one arm kills", []byte{0xd3, 5, 1, 1, 13, 4, 1, 0x52, 1, 0, 1, 1, 0}, 0},
		{"consumer after partial kill", []byte{0x51, 5, 1, 1, 0xd4, 5, 1, 1, 0x3d, 0x52, 1}, 0},
		{"observer before kill", []byte{0x51, 5, 1, 1, 0xd4, 5, 1, 1, 0xde, 0x52, 1}, 0},
		{"bank guard before kill", []byte{0x51, 5, 1, 1, 0x3f, 0xdf, 0x52, 1}, 0},
		{"slot bank guard before kill", []byte{0x51, 5, 1, 1, 0x3f, 5, 1, 0xdf, 0x52, 1}, 0},
		{"dead word result before pixel barrier", []byte{0xd3, 5, 1, 1, 0xd4, 0x4c, 0x52, 1}, 0},
		{"reader keeps word result live", []byte{0xd3, 5, 1, 1, 0xd4, 0xde, 0x52, 1}, 4},
		{"dynamic loop target", []byte{0x51, 5, 1, 1, 0x3c, 1, 0x52, 1}, 0},
		{"cycle without kill", []byte{0xd3, 5, 1, 1, 5, 0xfe, 1, 0}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rom := make([]byte, 32768)
			copy(rom, tc.code)
			p, err := Compile(rom, []uint32{0x8000}, 32)
			if err != nil {
				t.Fatal(err)
			}
			r := p.regions[0x8000]
			if r == nil || len(r.edges) != 1 || r.edges[0].killCredit != tc.credit {
				t.Fatalf("expected %d instructions to prove kill, got %+v", tc.credit, r)
			}
			if tc.credit > r.edges[0].count {
				var body bytes.Buffer
				r.emit(&body)
				if strings.Count(body.String(), "goto block_8004;") != 2 {
					t.Fatalf("short grants must retain the direct edge after publication\n%s", body.String())
				}
			}
		})
	}
}

// Compare a full grant against repeated one-instruction grants using the
// generated scalar labels. Exercise every cut before and after the slot,
// as well as stalls, an observing ROM reader, and multi-region proofs.
func TestCompiledExitFlags(t *testing.T) {
	rom := make([]byte, 32768)
	var roots []uint32
	add := func(code ...byte) {
		offset := len(roots) * 16
		copy(rom[offset:], code)
		roots = append(roots, 0x8000+uint32(offset))
	}
	for op := byte(6); op <= 15; op++ {
		for _, producer := range [][]byte{{0x51}, {0x3f, 0x61}, {0x20, 0xb1}, {0x9e}, {0xc0}} {
			add(append(producer, op, 4, 1, 0x52, 1, 0, 0x63, 1)...)
			if op >= 8 && op <= 11 {
				add(append(producer, op, 4, 0xd0, 0x52, 1, 0, 0x63, 1)...)
				add(append(producer, op, 4, 0x53, 0x52, 1, 0, 0x63, 1)...)
			}
		}
	}
	add(0x51, 5, 1, 1, 0xd4, 5, 1, 1, 0x52, 1)
	add(0xd3, 5, 1, 1, 13, 4, 1, 0x52, 1, 0, 1, 1, 0xd4)
	add(0x61, 8, 1, 0xde, 0x52, 1)
	add(0xe6, 8, 1, 0xd1)
	add(0x51, 0x3d, 8, 1, 0x52, 0x52, 1)
	add(0x51, 5, 1, 1, 0xd4, 5, 1, 1, 0xde, 0x52, 1)
	p, err := Compile(rom, roots, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = p.Emit(&out); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(&out, "const unsigned test_roots = %d;\n", len(roots))
	checkProgram(t, out.Bytes(), "testdata/edge_flags.c")
}
