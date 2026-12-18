package gsu

import (
	"bytes"
	"fmt"
	"slices"
	"testing"
)

// Recompute the omitted ADD's flag proof in each copy. ALT1 changes
// the killing ADD to an ADC, keeping the carry from the double live.
func TestMathCopies(t *testing.T) {
	image := make([]byte, 32768)
	var roots []uint32
	for i, prefix := range []byte{1, 0x3d} {
		off := i * 0x400
		tail := tailDiamond()
		copy(tail[2:], []byte{0x50, 0xc0, prefix, 0x53})
		stream := []byte{0x2f, 0x1d, 0x50, 0xc0, prefix, 0x53, 0x31, 0x12, 0xef, 0xde, 0xd1, 0x3c, 0xd1}
		// The second double has dead carry in the primary region only.
		// A short grant must publish it at the end of the first slice.
		short := []byte{0x50, 0xc0, prefix, 0x53, 0xd1, 0x52, 0x50, 0xc0, 0x54, 0xd2, 0x57}
		for j, code := range [][]byte{tail, stream, short} {
			pos := off + j*0x100
			roots = append(roots, uint32(0x8000+pos))
			copy(image[pos:], code)
		}
	}
	p, err := (CompileOptions{Math: true}).Compile(image, roots, 512)
	if err != nil {
		t.Fatal(err)
	}
	p.EnableROMStreams()
	for i, path := range []string{"loop_tail", "rom_stream", "slice"} {
		for k := 0; k < 2; k++ {
			pc := roots[i+3*k]
			if i != 2 {
				pc += 2
			}
			if path == "slice" && !slices.Contains(p.Report.Math.Extract, pc+7) {
				t.Fatalf("missing primary extract at %x", pc+7)
			}
			var hits []uint32
			for _, c := range p.Report.Math.Copies {
				if c.Path == path && c.Start == pc {
					hits = append(hits, c.Extract...)
				}
			}
			var want []uint32
			if k == 0 {
				want = []uint32{pc + 1}
			}
			if !slices.Equal(hits, want) {
				t.Fatalf("%s at %x: want %x, got %x (%+v)", path, pc, want, hits, p.Report.Math)
			}
		}
	}
	var source bytes.Buffer
	fmt.Fprintln(&source, "#define SNESRECOMP_GSU_PROFILE 1\n#define sr_gsu_linear_rom_stream fixture_stream")
	if err := p.Emit(&source); err != nil {
		t.Fatal(err)
	}
	checkProgram(t, source.Bytes(), "testdata/math_copies.c")
}
