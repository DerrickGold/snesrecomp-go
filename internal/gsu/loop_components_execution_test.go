package gsu

import (
	"bytes"
	"fmt"
	"testing"
)

// Four independent cycles share a dispatch page. The scalar labels remain
// entry points, even for instructions inside an outlined region.
func TestLoopComponentsExecution(t *testing.T) {
	image := make([]byte, 32768)
	roots := []uint32{0x8000, 0x8040, 0x8080, 0x80c0}
	// Both edges can carry R0 and R7. BNE tests R6 before the INC R3 slot.
	copy(image, []byte{
		0x51, 0xd7, 5, 1, 1,
		0x57, 0xd7, 0x34, 0xe6, 8, 0xf5, 0xd3, 0,
	})
	// ALT1 in a delay slot selects ADC. Direct entry uses ADD instead.
	copy(image[0x40:], []byte{
		0x51, 5, 1, 0x3d,
		0x52, 0x34, 0xe6, 8, 0xf7, 0xd3, 0,
	})
	// RAMB toggles the selected bank each lap. ROMB splits off the
	// following R14 write, which can fault at that exact instruction.
	copy(image[0x80:], []byte{
		0xb5, 0x3e, 0xdf, 0x41, 0x34, 0xb3, 0x3f, 0xdf,
		0xde, 0xef, 0x34, 0xd5, 0xe6, 8, 0xf1, 1, 0,
	})
	// A diamond rejoins a long region with short-grant slices and a
	// ROM observer. The two paths change different address registers.
	copy(image[0xc0:], []byte{
		0x51, 8, 6, 0xd7,
		0x52, 0xd3, 5, 5, 1,
		0x63, 5, 1, 0xd4,
		0x57, 0xd7, 0x34, 0xde, 0x53, 0x43, 0xe5, 0xd3, 0x54, 0xe6, 8, 0xe7, 1, 0,
	})
	for _, forward := range []bool{false, true} {
		t.Run(fmt.Sprintf("forward=%t", forward), func(t *testing.T) {
			p, err := Compile(image, roots, 128)
			if err != nil {
				t.Fatal(err)
			}
			if forward {
				p.EnableEdgeLocals()
				if p.regions[0x8000].outRegs == 0 {
					t.Fatal("fixture does not forward through cycle edges")
				}
			}
			p.EnableLoopComponents()
			if p.Report.LoopComponents != len(roots) || p.Report.PrefixEdges == 0 || p.Report.SliceRegions == 0 {
				t.Fatalf("missing outlined cycles, prefix join or slices: %+v", p.Report)
			}
			var out bytes.Buffer
			fmt.Fprintln(&out, "#define SNESRECOMP_GSU_PROFILE 1")
			if err := p.Emit(&out); err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(out.Bytes(), []byte("page_cycle_")) {
				t.Fatal("no outlined cycle function")
			}
			fmt.Fprintf(&out, "const unsigned expectForward = %t;\n", forward)
			fmt.Fprintln(&out, "const unsigned starts[] = {")
			for _, i := range p.code {
				fmt.Fprintf(&out, "0x%x,\n", i.pc)
			}
			fmt.Fprintln(&out, "0};")
			checkProgram(t, out.Bytes(), "testdata/loop_components_execution.c")
		})
	}
}
