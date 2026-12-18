package gsu

import (
	"bytes"
	"fmt"
	"testing"
)

// Forward live register values through transfers and distinguish entry via
// a direct edge from a fresh dispatch into the same target after a grant.
func TestEdgeLocalExecution(t *testing.T) {
	rom := make([]byte, 32768)
	var roots []uint32
	add := func(code ...byte) {
		offset := len(roots) * 32
		copy(rom[offset:], code)
		roots = append(roots, 0x8000+uint32(offset))
	}
	// The condition uses the original ADD. The selected arm consumes
	// the value *after* the slot, even when the slot replaces it.
	for _, slot := range []byte{1, 0xd0, 0x54} {
		add(0x51, 8, 4, slot, 0x52, 0x34, 0, 0x63, 0x34, 0)
	}
	// INC Rn, BRA, NOP. Read the carried Rn as an ADD operand before
	// replacing it and allowing a ROM observer to see the final values.
	for n := byte(0); n < 12; n++ {
		add(0xd0+n, 5, 1, 1, 0x50+n, 0xe0+n, 0xde, 0)
	}
	// Each arm supplies a different input at this unprefixed join. Fetch
	// the other from the device, and both on a direct external arrival.
	add(0x51, 8, 5, 1, 0xd7, 5, 5, 1, 0xe8, 5, 1, 1, 0x57, 0x58, 0xd7, 0xd8, 0xde, 0)
	join := roots[len(roots)-1] + 12
	// Forward R0 and R3 through a receiver that also supplies both
	// outgoing values. A grant can expire at either handoff.
	add(0x51, 0xd3, 5, 1, 1, 0x53, 0xd3, 5, 1, 1, 0x53, 0xe3, 0xde, 0)
	// A bounded loop. The back edge and exit consume different values.
	add(0x51, 0xd7, 0xe6, 8, 0xfb, 1, 0x57, 0xd7, 0xde, 0)
	// A load as producer and a store as the first consumer.
	add(0x41, 5, 1, 1, 0x34, 0x52, 0xde, 0)
	// One arm observes before overwrite. The other arm observes after.
	add(0x51, 8, 4, 1, 0x52, 0xde, 0, 0xde, 0x63, 0)
	// LINK #4 supplies R11 to the ADD at the literal target.
	target := 0x8000 + len(roots)*32 + 8
	add(0x94, 0xff, byte(target), byte(target>>8), 1, 0, 0, 0, 0x5b, 0xdb, 0xde, 0)

	// These combinations exercise implicit clobbers, a dead incoming
	// value, paired ROM reads and two in-place store/load sequences.
	add(0xd4, 0xd6, 5, 1, 1, 0x3d, 0x9f, 0xd4, 0xd6, 0)
	add(0xd6, 5, 1, 1, 0x9f, 0x13, 4, 0xd6, 0)
	add(0xd3, 5, 1, 1, 0xa3, 4, 0xd4, 0)
	add(0x51, 5, 1, 1, 0x52, 0xfe, 0, 0x80, 0xef, 0xde, 0, 0)
	add(0x51, 5, 1, 1, 0x31, 0x41, 0x34, 0x44, 0)
	add(0x51, 5, 1, 1, 0x41, 0x32, 0xd1, 0xd1, 0xd2, 0xd2, 0x41, 0x32, 0)
	p, err := Compile(rom, roots, 512)
	if err != nil {
		t.Fatal(err)
	}
	p.EnableEdgeLocals()
	if p.Report.EdgeLocalWrites == 0 {
		t.Fatal("graph did not enable any cross-edge local writes")
	}
	t.Logf("%d edge-local writes", p.Report.EdgeLocalWrites)
	var out bytes.Buffer
	fmt.Fprintln(&out, "#define SNESRECOMP_GSU_PROFILE 1")
	if err := p.Emit(&out); err != nil {
		t.Fatal(err)
	}
	p.EnableEdgeLocals()
	var again bytes.Buffer
	if err := p.Emit(&again); err != nil || !bytes.HasSuffix(out.Bytes(), again.Bytes()) {
		t.Fatalf("forwarding plan is not idempotent: %v", err)
	}
	fmt.Fprintln(&out, "const unsigned starts[] = {")
	for _, pc := range append(roots, join) {
		fmt.Fprintf(&out, "0x%x,\n", pc)
	}
	fmt.Fprintln(&out, "0};")
	checkProgram(t, out.Bytes(), "testdata/edge_local_execution.c")
}
