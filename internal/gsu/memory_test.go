package gsu

import (
	"bytes"
	"fmt"
	"testing"
)

// Compare grouped transfers with single-instruction issue from every decoded
// entry, including prefixes and branch slots. Each snippet falls into STOP.
func TestMemoryDifferential(t *testing.T) {
	image := make([]byte, 32768)
	var roots []uint32
	add := func(code ...byte) uint32 {
		offset := 64 * len(roots)
		copy(image[offset:], code)
		pc := uint32(0x8000 + offset)
		roots = append(roots, pc)
		return pc
	}
	// Ordered, potentially overlapping word copy. Reload a third word
	// after the two stores. SBK must use the address before INC R1.
	add(0x41, 0x32, 0xd1, 0xd1, 0xd2, 0xd2, 0x41, 0x32,
		0xd1, 0xd1, 0x41, 0xd1, 0x54, 0x90)
	// Both orders of updating the indices, including wrapping and
	// forward overlap. SBK sees the second destination without masking.
	add(0x41, 0x32, 0xd2, 0xd2, 0xd1, 0xd1, 0x41, 0x32, 0xd2, 0x90)
	add(0x41, 0xd1, 0xd1, 0x12, 0x53, 0x41, 0x3d, 0x92, 0x90)
	add(0x41, 0xd1, 0xd1, 0x13, 0x54, 0x41, 0xd1, 0xd1, 0x15, 0x56, 0x41, 0x90)
	// Three independent destination registers, and one dependent address.
	add(0x14, 0x41, 0xd1, 0xd1, 0x15, 0x41, 0xd1, 0xd1, 0x16, 0x41, 0x44, 0x32)
	// The pointer itself is overwritten by the load. SBK still targets
	// the old pointer, while the following load consumes its new value.
	add(0x41, 0x11, 0x41, 0xb4, 0x90, 0x41, 0x32, 0x42, 0x90)
	// Descending byte stores and a byte load followed by a full word SBK.
	add(0x3d, 0x41, 0x3d, 0x32, 0xe2, 0x3d, 0x32, 0xe2, 0x3d, 0x42, 0x90, 0x41)
	// LMS/SMS scale the operand. LM/SM use raw 16-bit addresses. The
	// high addresses alias low RAM only for the smallest allocation.
	add(0x3d, 0xa4, 0xff, 0x3e, 0xa4, 0, 0x3d, 0xf5, 0xff, 0xff,
		0x3e, 0xf5, 0x01, 0x80, 0x3d, 0xf6, 0x01, 0, 0x3d, 0xf7, 0, 0x80,
		0x3f, 0xf8, 0xff, 0x7f, 0xb6, 0x90)
	// Repeated SBKs reuse the high address in the latch, even when the
	// physical address wraps. Low-only constants need no dynamic mask.
	add(0x3d, 0xf0, 0xff, 0xff, 0xd0, 0x90, 0xd0, 0x90)
	add(0x3d, 0xa0, 0x09, 0x3e, 0xa0, 0x0a, 0xd0, 0x90)
	// Mask the last even word and store it to a mirrored literal, then SBK.
	add(0x3d, 0xf0, 0xfe, 0xff, 0x3e, 0xf0, 0, 0x80, 0xd0, 0x90)
	// RAMB changes the bank but retains the previous transfer address.
	add(0x41, 0x32, 0xb3, 0x3e, 0xdf, 0x90, 0x42, 0x31)
	// R14 latches ROM. Test both sides of that callback.
	add(0x42, 0x31, 0x1e, 0x41, 0xef, 0x90, 0x42, 0x31)
	// SBK in a conditional delay slot executes on either branch arm.
	add(0x41, 0x32, 0x41, 0x08, 3, 0x90, 0x32, 0xd2, 0x41, 0x32)
	// The hook at NOP sees a committed load. The following SBK must
	// honor any change it made to the previous address.
	hook := add(0x41, 0x32, 0x41, 0x01, 0x90, 0x42, 0x31) + 3

	// A delayed ALT2 selects RAMB in a specialized prefix head, then
	// rejoins a suffix that must already see the new bank.
	add(0xb3, 0x05, 1, 0x3e, 0xdf, 0x41, 0x32)
	// Cutting the grant just after ALT2 forces scalar RAMB followed by
	// a new switch entry in the same C page. Also change the bank twice.
	add(0x3e, 0xdf, 0x41, 0x32, 0xb3, 0x3e, 0xdf, 0x41, 0x32)
	// A load targeting R14 exposes the raw (unmirrored) address and
	// RAM contents to the ROM reader. Exercise odd and mirrored words.
	add(0x3d, 0xfe, 0xff, 0x7f, 0x3e, 0xf2, 1, 0x80, 0x3d, 0xfe, 0xff, 0xff, 0x90)

	p, err := Compile(image, roots, 256, hook)
	if err != nil {
		t.Fatal(err)
	}
	if p.Report.PrefixEdges == 0 {
		t.Fatal("missing prefix-selected RAMB")
	}
	if p.Report.WordCopies < 2 || p.Report.WordPairs <= p.Report.WordCopies {
		t.Fatal("fixture no longer exercises both indexed transfer paths")
	}
	var out bytes.Buffer
	if err := p.Emit(&out); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(&out, "const uint16_t memory_entries[] = {")
	for _, i := range p.code {
		if i.op != 0 {
			fmt.Fprintf(&out, "0x%x,\n", i.pc)
		}
	}
	fmt.Fprintln(&out, "0};")
	for _, expr := range []string{
		"fx_ram_even_word(ram_bank + (0xfffe & ram_mask))",
		"fx_ram_store_even_word(ram_bank + (0x8000 & ram_mask),",
	} {
		if !bytes.Contains(out.Bytes(), []byte(expr)) {
			t.Fatalf("missing masked literal %q", expr)
		}
	}
	// The runtime must enforce the program's requirement even when compiled
	// separately without the define. Keep testing arbitrary host alignment too.
	fmt.Fprintln(&out, "const unsigned aligned_ram = SNESRECOMP_GSU_ALIGNED_RAM;")
	checkProgram(t, out.Bytes(), "testdata/memory.c")
	aligned := append([]byte("#define SNESRECOMP_GSU_ALIGNED_RAM 1\n"), out.Bytes()...)
	checkProgram(t, aligned, "testdata/memory.c")
}
