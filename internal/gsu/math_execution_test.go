package gsu

import (
	"bytes"
	"fmt"
	"testing"
)

// Three independent rows share the input vector. The ordinary 32 + 32 + 6
// partition splits the second row between FMULT and TO/ROL. The alias
// version writes the next row's first coefficient after each of rows 0, 1.
func TestMathExecution(t *testing.T) {
	image := make([]byte, 32768)
	roots := []uint32{0x8000, 0x8100, 0x8200, 0x8300, 0x8400, 0x8500, 0x8600}
	var hook uint32
	for i, pc := range roots[:3] {
		out := byte(0x60)
		if i == 1 {
			out = 0x41
		}
		code := []byte{2, 0x3d, 0xa1, 0x20, 0x3d, 0xa2, 0x21, 0x3d, 0xa3, 0x22}
		for row := byte(0); row < 3; row++ {
			if i == 2 && row == 1 {
				hook = pc + uint32(len(code)) + 5 // TO R5 after FMULT
			}
			code = append(code,
				0x3d, 0xa6, 0x40+row, 0xb1, 0x9f, 0x15, 4,
				0x3d, 0xa6, 0x43+row, 0xb2, 0x9f, 4, 0x15, 0x55,
				0x3d, 0xa6, 0x46+row, 0xb3, 0x9f, 4, 0x55,
				0x3e, 0xa0, out+row)
		}
		copy(image[pc-0x8000:], code)
	}
	// Signed byte products, reduction, double, HIB, scale. The final
	// plain ADD kills C/V. In the second version ADC consumes carry.
	for i, pc := range roots[3:5] {
		code := []byte{0xb1, 0x15, 0x82, 0xb3, 0x84, 0x55, 0x50, 0xc0, 0x87}
		if i == 1 {
			code = append(code, 0x3d)
		}
		copy(image[pc-0x8000:], append(code, 0x58))
	}
	// An addition can consume the same product twice. Two distinct
	// producer sites must not be lowered as three capture sites.
	copy(image[0x500:], []byte{0xb1, 0x9f, 0x15, 4, 0xb2, 0x9f, 4, 0x55, 0x55, 0xa5, 1, 0x55})
	// A signed multiply feeds a scaling expression across a direct
	// branch. With edge locals R0 arrives unpublished at the receiver.
	copy(image[0x600:], []byte{0xb1, 0x82, 5, 12, 1})
	copy(image[0x610:], []byte{0x50, 0xc0, 0x87, 0x58})
	base, err := Compile(image, roots, 512, hook)
	if err != nil {
		t.Fatal(err)
	}
	pc := roots[0]
	for _, want := range []int{32, 32, 6} {
		r := base.regions[pc]
		if r == nil || r.count != want {
			t.Fatalf("unexpected uncombined matrix region at %x: %+v", pc, r)
		}
		pc = r.end
	}
	for _, forward := range []bool{false, true} {
		t.Run(fmt.Sprintf("edge-locals=%t", forward), func(t *testing.T) {
			p, err := (CompileOptions{Math: true}).Compile(image, roots, 512, hook)
			if err != nil {
				t.Fatal(err)
			}
			m := p.Report.Math
			if m == nil || m.Groups < 2 || m.Passes < 3 || len(m.Wide) < 2 || len(m.Dot3) < 4 || len(m.Extract) < 2 {
				t.Fatalf("incomplete math report: %+v", m)
			}
			if forward {
				p.EnableEdgeLocals()
				if p.regions[0x8610].inRegs&1 == 0 {
					t.Fatal("missing R0 edge input")
				}
			}
			var source bytes.Buffer
			fmt.Fprintln(&source, "#define SNESRECOMP_GSU_PROFILE 1")
			fmt.Fprintf(&source, "const unsigned observer_pc = %#x;\n", hook)
			if err := p.Emit(&source); err != nil {
				t.Fatal(err)
			}
			checkProgram(t, source.Bytes(), "testdata/math_execution.c")
		})
	}
}
