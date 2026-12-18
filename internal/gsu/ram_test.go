package gsu

import (
	"strings"
	"testing"
)

func TestRAMGroups(t *testing.T) {
	// Two variable-address transfers, a latched store, a bank change,
	// two direct transfers, an observable callback and a singleton.
	mk := func(op, alt byte, arg uint16) nativeOp {
		return nativeOp{instruction: instruction{op: op, literal: arg, size: 1}, operands: operands{alt: alt}}
	}
	r := region{ops: []nativeOp{
		mk(0x41, 0, 0), mk(0x32, 1, 0), mk(0xd2, 0, 0), mk(0x90, 0, 0), mk(0x43, 0, 0),
		mk(0xdf, 2, 0),
		mk(0xa3, 1, 0xff), mk(0xf4, 2, 0x7fff), mk(0x90, 0, 0),
		mk(0xde, 0, 0), mk(0x46, 0, 0),
	}}
	var report Report
	r.planRAM(&report)
	if report.RAMGroups != 2 || report.RAMGroupedAccesses != 7 {
		t.Fatalf("got %d groups and %d accesses", report.RAMGroups, report.RAMGroupedAccesses)
	}
	var code strings.Builder
	for j, o := range r.ops {
		if o.ram.publish != (j == 1 || j == 4 || j == 7) {
			t.Errorf("operation %d publishes %v", j, o.ram.publish)
		}
		o.emit(&code)
	}
	for expr, want := range map[string]int{
		"ram_bank = fx_ram_bank(g)": 1, "g->ramaddr = ": 4, "fx_load(g,": 0,
		"fx_ram_word(ram_bank,": 3, "fx_ram_even_word(ram_bank + 0x01fe)": 1,
		"ram_bank[0x7fff] = (uint8_t)v; ram_bank[0x7ffe] =": 2,
	} {
		if n := strings.Count(code.String(), expr); n != want {
			t.Errorf("%q occurs %d times, want %d\n%s", expr, n, want, code.String())
		}
	}
}

func TestRAMGroupBarriers(t *testing.T) {
	// Operand-selected writes to R14 and implicit ROM latches must see the
	// correct transfer address. An access at the barrier publishes its own latch.
	barriers := []nativeOp{{instruction: instruction{op: 0x41}, operands: operands{dst: 14}}}
	for _, op := range []byte{0x4c, 0x4e, 0xdf, 0xde, 0xee, 0x1e, 0xae, 0xfe} {
		barriers = append(barriers, nativeOp{instruction: instruction{op: op}})
	}
	for _, b := range barriers {
		m := nativeOp{instruction: instruction{op: 0x42}}
		r := region{ops: []nativeOp{m, b, m}}
		var report Report
		r.planRAM(&report)
		if report.RAMGroups != 0 {
			t.Errorf("crossed %02x dst=%d", b.op, b.dst)
		}
	}
}

// A switch page can enter a region whose memory op lies in the next
// page. Keep the window in the calling page even though its own opcode
// would not require it. Separate scalar entries still use ordinary issue.
func TestRAMWindowAcrossPage(t *testing.T) {
	rom := make([]byte, 32768)
	copy(rom[dispatchMask:], []byte{0x01, 0x3d, 0xf1, 0xff, 0x7f, 0x3e, 0xf2, 0x01, 0x80})
	p, err := Compile(rom, []uint32{uint32(0x8000 + dispatchMask)}, 32)
	if err != nil {
		t.Fatal(err)
	}
	var code strings.Builder
	if err := p.Emit(&code); err != nil {
		t.Fatal(err)
	}
	for expr, want := range map[string]int{
		"uint8_t *ram_bank = fx_ram_bank(g);":              1,
		"const unsigned ram_mask =":                        1,
		"ram_bank[0x7fff] | ((uint16_t)ram_bank[0x7ffe]":   1,
		"fx_ram_store_word(ram_bank, (0x8001 & ram_mask),": 1,
		"g->ramaddr = 0x8001;":                             1,
	} {
		if n := strings.Count(code.String(), expr); n != want {
			t.Errorf("%q occurs %d times, want %d", expr, n, want)
		}
	}
}
