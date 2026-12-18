package cpu65816

import (
	"crypto/sha256"
	"fmt"
	"testing"
)

func TestEstimateClocks(t *testing.T) {
	for _, tc := range []struct {
		op, m, x byte
		want     ClockEstimate
	}{
		{0xa9, 0, 1, ClockEstimate{Base: 24}}, // LDA #imm16
		{0xa2, 0, 1, ClockEstimate{Base: 16}}, // LDX #imm8
		{0x0a, 0, 1, ClockEstimate{Base: 14}}, // ASL A
		{0xe6, 0, 1, ClockEstimate{Base: 54, DirectPage: 6}},
		{0xb1, 1, 1, ClockEstimate{Base: 40, DirectPage: 6, Uncertain: true}},
		{0xb1, 1, 0, ClockEstimate{Base: 46, DirectPage: 6}},
		{0x91, 1, 1, ClockEstimate{Base: 46, DirectPage: 6}},
		{0xb7, 0, 1, ClockEstimate{Base: 56, DirectPage: 6}},
		{0xad, 0, 1, ClockEstimate{Base: 40, IORebate: 4}},
		{0xae, 0, 1, ClockEstimate{Base: 32}}, // No rebate on LDX.
		{0x7d, 1, 1, ClockEstimate{Base: 32, IORebate: 2, Uncertain: true}},
		{0x48, 0, 1, ClockEstimate{Base: 30}},
		{0x40, 1, 1, ClockEstimate{Base: 52, Stop: true}},
		{0xd0, 1, 1, ClockEstimate{Base: 16, Stop: true, Taken: 6}},
		{0x80, 1, 1, ClockEstimate{Base: 22, Stop: true}},
		{0x44, 1, 1, ClockEstimate{Base: 48, Uncertain: true}},
		{0x54, 1, 1, ClockEstimate{Base: 48, Uncertain: true}},
		{0xcb, 1, 1, ClockEstimate{Base: 20, Stop: true, Uncertain: true}},
		{0xdb, 1, 1, ClockEstimate{Base: 20, Stop: true, Uncertain: true}},
	} {
		i, err := Decode([]byte{tc.op, 0x00, 0x21, 0x00}, 0, 0x8000, 0, tc.m, tc.x)
		if err != nil {
			t.Fatal(err)
		}
		if got := EstimateClocks(i, tc.m, tc.x); got != tc.want {
			t.Errorf("opcode %02x M=%d X=%d got %+v, want %+v", tc.op, tc.m, tc.x, got, tc.want)
		}
	}
}

func TestClockProbeParity(t *testing.T) {
	// Generated once from the independent host probe's timing.py rows
	// using measure's adjustment rules. Cover both edges of the I/O window
	// and all four widths without shipping the probe or requiring Python.
	// Uncertain is additional metadata and does not affect charged clocks.
	for mx, want := range []string{
		"7fe91766a2345f4eeaa9e5b0d4e8b48a35b492eb37f3cfef70ac7a4716ad84ba",
		"3b418b58c510a6f18cfc94a923d16baa16785da2e7b022d56c509efc25df18f4",
		"c5979a09ec6cfb5231d65a43bb8c73492997b613b9dff64013085d3ba21eddcc",
		"beba1a3b02166c2c897884859edb8c9d9060345201fa9b01a7130ed96ec4501b",
	} {
		m, x := uint8(mx>>1), uint8(mx&1)
		digest := sha256.New()
		for op := 0; op < 256; op++ {
			for _, hi := range []byte{0x1f, 0x20, 0x5f, 0x60} {
				i, err := Decode([]byte{byte(op), 0x34, hi, 0x00}, 0, 0x8000, 0, m, x)
				if err != nil || i == nil {
					t.Fatalf("decode %02x M=%d X=%d: %v", op, m, x, err)
				}
				c := EstimateClocks(i, m, x)
				fmt.Fprintf(digest, "%02x,%02x,%d,%d,%d,%d,%d,%t\n", op, hi, i.Length, c.Base, c.DirectPage, c.IORebate, c.Taken, c.Stop)
			}
		}
		if got := fmt.Sprintf("%x", digest.Sum(nil)); got != want {
			t.Errorf("M=%d X=%d clock digest=%s, want %s", m, x, got, want)
		}
	}
}
