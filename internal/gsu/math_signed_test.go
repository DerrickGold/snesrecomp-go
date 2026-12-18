package gsu

import (
	"bytes"
	"fmt"
	"testing"
)

// Keep matched arithmetic and near misses in a single generated program.
// The fixture enters with full grants and also cuts at every prefix and op.
func TestMathSigned(t *testing.T) {
	image := make([]byte, 32768)
	var roots []uint32
	add := func(code ...byte) uint32 {
		pc := uint32(0x8000 + 64*len(roots))
		copy(image[pc-0x8000:], code)
		roots = append(roots, pc)
		return pc
	}
	chain := []byte{0x81, 0x52, 0x50, 0xc0, 0x83, 0x54}
	base := add(chain...)
	// Determinant with dead R5, then one with a shared subtotal that
	// survives the scaled result and must be consumed again by ADD R5.
	add(0xb1, 0x15, 0x82, 0xb3, 0x84, 0x65, 0x50, 0xc0, 0x86, 0x57, 0xa5, 0)
	shared := add(0xb1, 0x15, 0x82, 0x25, 0x53, 0xb3, 0x84, 0x65, 0x50, 0xc0, 0x86, 0x55)
	add(0xb1, 0x15, 0x82, 0xb3, 0x84, 0x55, 0x50, 0xc0, 0x87, 0x58)
	// Carry into ADC comes from the double, or from before the MUL.
	// The product alone doesn't kill V or C. LOB isn't a scaled HIB.
	add(0x81, 0x52, 0x50, 0xc0, 0x83, 0x3d, 0x54)
	add(0x81, 0x3d, 0x52, 0x50, 0xc0, 0x83, 0x54)
	add(0x81, 0x52, 0x50, 0xc0, 0x83)
	add(0x81, 0x52, 0x50, 0x9e, 0x83, 0x54)
	add(0x81, 0x52, 0xc0, 0x83, 0x54)
	add(0x81, 0x52, 0xc0, 0x80, 0x54)
	// Repeated operand, selected destination, unsigned multiply,
	// immediate factor, external use via a store and reload of the sum.
	add(0x80, 0x50, 0x50, 0xc0, 0x80, 0x50)
	add(0x11, 0x81, 0xb1, 0x52, 0x50, 0xc0, 0x83, 0x54)
	add(0x3d, 0x81, 0x52, 0x50, 0xc0, 0x83, 0x54)
	add(0x81, 0x52, 0x50, 0xc0, 0x3e, 0x83, 0x54)
	add(0x81, 0x52, 0x37, 0x50, 0xc0, 0x83, 0x54, 0x15, 0x47)
	// A deferred expression cannot reread an input after INC, or
	// borrow flags from the post-branch slot. The two chains overlap.
	add(0x81, 0xd1, 0x52, 0x50, 0xc0, 0x83, 0x54)
	add(0x81, 0x52, 0x50, 0xc0, 0x83, 0x54, 0x0b, 3, 0x50, 0xd3, 0xd4, 0x55)
	add(0x81, 0x52, 0x50, 0xc0, 0x83, 0x54, 0x50, 0xc0, 0x85, 0x56)
	hook := add(chain...) + 2
	// A branch forwards an unpublished R0 to the first multiply.
	edge := add(0xb1, 0x82, 5, 12, 1)
	copy(image[edge+16-0x8000:], chain)
	for _, forward := range []bool{false, true} {
		t.Run(fmt.Sprintf("edge-locals=%t", forward), func(t *testing.T) {
			p, err := (CompileOptions{Math: true}).Compile(image, roots, 512, hook)
			if err != nil {
				t.Fatal(err)
			}
			if forward {
				p.EnableEdgeLocals()
				if p.regions[edge+16].inRegs&1 == 0 {
					t.Fatal("missing R0 edge input")
				}
			}
			var source bytes.Buffer
			fmt.Fprintln(&source, "#define SNESRECOMP_GSU_PROFILE 1")
			fmt.Fprintf(&source, "const unsigned base = %#x, shared = %#x, hook = %#x, edge = %#x;\n", base, shared, hook, edge)
			fmt.Fprint(&source, "const unsigned starts[] = {")
			for _, pc := range roots {
				fmt.Fprintf(&source, "%#x,", pc)
			}
			fmt.Fprintln(&source, "0};")
			if err := p.Emit(&source); err != nil {
				t.Fatal(err)
			}
			checkProgram(t, source.Bytes(), "testdata/math_signed.c")
		})
	}
}

// A repeated use is a DAG, not two independent subtrees. Each byte
// multiply can appear in the main region and its restart slice, with
// two sign extensions each. Allow another copy for ordinary fallback.
func TestMathSignedBoundedSource(t *testing.T) {
	for _, op := range []byte{0x80, 0x60} {
		image := make([]byte, 32768)
		code := append([]byte{0x81}, bytes.Repeat([]byte{op}, 10)...)
		code = append(code, 0x52)
		copy(image, code)
		p, err := (CompileOptions{Math: true}).Compile(image, []uint32{0x8000}, 64)
		if err != nil {
			t.Fatal(err)
		}
		var source bytes.Buffer
		if err := p.Emit(&source); err != nil {
			t.Fatal(err)
		}
		if count := bytes.Count(source.Bytes(), []byte("fx_signed8(")); count > 6*len(code) {
			t.Fatalf("repeated op %02x duplicated its inputs: %d sign extensions for %d instructions", op, count, len(code))
		}
	}
}
