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
		{[]byte{0xd0, 0xfe}, false},             // BNE
	} {
		i, err := Decode(append(tc.bytes, 0, 0, 0), 0, 0x8000, 0, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		if got := NeedsExactClock(i); got != tc.want {
			t.Errorf("% x: got %t, want %t", tc.bytes, got, tc.want)
		}
	}
	if !NeedsExactClock(nil) {
		t.Error("a missing instruction must stay exact")
	}
}
