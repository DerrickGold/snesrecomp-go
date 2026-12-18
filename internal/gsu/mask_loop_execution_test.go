package gsu

import (
	"bytes"
	"slices"
	"testing"
)

func TestMaskLoopExecution(t *testing.T) {
	image := make([]byte, 32768)
	var roots []uint32
	// Cover both shift directions, both carry tests and both X steps,
	// with a different counter register in each synthetic loop.
	for i := byte(0); i < 9; i++ {
		offset := int(i) * 16
		roots = append(roots, 0x8000+uint32(offset))
		shift := []byte{0x50, 3}[i&1]
		carry := []byte{0x0c, 0x0d}[i>>1&1]
		step := []byte{0xd1, 0xe1}[i>>2&1]
		copy(image[offset:], []byte{
			shift, carry, 3, 1, 0x4c, 0xe1,
			0xe3 + i, 8, 0xf7, step, 0xd2, 0xd2, 0,
		})
	}
	p, err := Compile(image, roots, 128)
	if err != nil {
		t.Fatal(err)
	}
	p.EnableMaskLoops()
	p.EnableEdgeLocals()
	p.EnableLoopComponents()
	if !slices.Equal(p.Report.MaskLoops, roots) {
		t.Fatalf("mask loops %x, expected %x", p.Report.MaskLoops, roots)
	}
	var out bytes.Buffer
	out.WriteString("#define SNESRECOMP_GSU_PROFILE 1\n")
	if err := p.Emit(&out); err != nil {
		t.Fatal(err)
	}
	checkProgram(t, out.Bytes(), "testdata/mask_loop_execution.c")
}
