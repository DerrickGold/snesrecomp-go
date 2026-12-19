package cpu65816

import "testing"

func TestNeedsExactClock(t *testing.T) {
	for _, tc := range []struct {
		bytes []byte
		want  bool
	}{
		{[]byte{0xa5, 0x12}, false},             // LDA dp
		{[]byte{0xa3, 0x02}, false},             // LDA sr,S
		{[]byte{0xad, 0x00, 0x1f}, false},       // LDA $1F00
		{[]byte{0x8d, 0x18, 0x21}, true},        // STA $2118
		{[]byte{0x8d, 0x0b, 0x42}, true},        // STA $420B (DMA)
		{[]byte{0xad, 0x30, 0x30}, true},        // LDA $3030 (coprocessor)
		{[]byte{0xad, 0x00, 0x70}, true},        // LDA $7000 (cartridge RAM window)
		{[]byte{0xad, 0x00, 0x80}, false},       // LDA $8000 (ROM)
		{[]byte{0xbd, 0x80, 0x1f}, true},        // LDA $1F80,X can reach $2000
		{[]byte{0xbd, 0x00, 0x1e}, false},       // LDA $1E00,X
		{[]byte{0xaf, 0x00, 0x20, 0x7e}, false}, // LDA $7E:2000 (WRAM)
		{[]byte{0xaf, 0x40, 0x21, 0x80}, true},  // LDA $80:2140 (APU port)
		{[]byte{0xaf, 0x00, 0x00, 0x70}, true},  // LDA $70:0000 (cartridge RAM)
		{[]byte{0xaf, 0x00, 0x21, 0xc0}, false}, // LDA $C0:2100 (ROM)
		{[]byte{0xb1, 0x10}, true},              // LDA (dp),Y
		{[]byte{0xa7, 0x10}, true},              // LDA [dp]
		{[]byte{0x58}, true},                    // CLI
		{[]byte{0x28}, true},                    // PLP
		{[]byte{0x40}, true},                    // RTI
		{[]byte{0xcb}, true},                    // WAI
		{[]byte{0x54, 0x7e, 0x7e}, true},        // MVN
		{[]byte{0x20, 0x00, 0x21}, false},       // JSR $2100 is a transfer, not data
		{[]byte{0x22, 0x00, 0x21, 0x00}, false}, // JSL
		{[]byte{0x6c, 0x00, 0x21}, true},        // JMP ($2100) reads the pointer there
		{[]byte{0x7c, 0x00, 0x90}, false},       // JMP ($9000,X) reads ROM
		{[]byte{0xc2, 0x30}, false},             // REP
		{[]byte{0xe2, 0x30}, false},             // SEP
		{[]byte{0xc2, 0x34}, true},              // REP also enables IRQs
		{[]byte{0xe2, 0x04}, true},              // SEP disables IRQs
		{[]byte{0x6c, 0xff, 0x1f}, true},        // word pointer overlaps $2000
		{[]byte{0xdc, 0xfe, 0x1f}, true},        // long pointer overlaps $2000
		{[]byte{0xd0, 0xfe}, false},             // BNE
	} {
		i, err := Decode(append(tc.bytes, 0, 0, 0), 0, 0x8000, 0, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		if got := NeedsExactClock(i, 1, 1); got != tc.want {
			t.Errorf("% x: got %t, want %t", tc.bytes, got, tc.want)
		}
	}
	if !NeedsExactClock(nil, 1, 1) {
		t.Error("a missing instruction must stay exact")
	}
}

func TestExactClockWidths(t *testing.T) {
	for _, tc := range []struct {
		bytes []byte
		// Each entry is the expected result for M0X0, M0X1, M1X0, M1X1.
		want [4]bool
	}{
		{[]byte{0x9d, 0, 0}, [4]bool{true, false, true, false}},             // STA $0000,X
		{[]byte{0xb9, 0, 0x90}, [4]bool{true, false, true, false}},          // LDA $9000,Y wraps
		{[]byte{0x7c, 0, 0x90}, [4]bool{true, false, true, false}},          // JMP ($9000,X)
		{[]byte{0xfc, 0, 0x1f}, [4]bool{true, true, true, true}},            // JSR ($1F00,X)
		{[]byte{0x95, 0}, [4]bool{true, false, true, false}},                // STA dp,X
		{[]byte{0x96, 2}, [4]bool{true, true, true, true}},                  // STX dp,Y with D=$1EFF
		{[]byte{0x8d, 0xff, 0x1f}, [4]bool{true, true, false, false}},       // STA $1FFF
		{[]byte{0x8e, 0xff, 0x1f}, [4]bool{true, false, true, false}},       // STX $1FFF
		{[]byte{0xbd, 0, 0x1f}, [4]bool{true, true, true, false}},           // LDA $1F00,X
		{[]byte{0xbf, 0, 0, 0x7e}, [4]bool{}},                               // WRAM either side
		{[]byte{0xbf, 0, 0x80, 0x7f}, [4]bool{true, false, true, false}},    // carry into bank $80
		{[]byte{0xbf, 0, 0x80, 0xff}, [4]bool{true, false, true, false}},    // wrap into bank $00
		{[]byte{0xaf, 0xff, 0xff, 0x6f}, [4]bool{true, true, false, false}}, // word reaches board RAM
	} {
		for mx, want := range tc.want {
			m, x := uint8(mx>>1), uint8(mx&1)
			i, err := Decode(tc.bytes, 0, 0x8000, 0, m, x)
			if err != nil {
				t.Fatal(err)
			}
			if got := NeedsExactClock(i, m, x); got != want {
				t.Errorf("% x M%d X%d: got %t, want %t", tc.bytes, m, x, got, want)
			}
		}
	}
}
