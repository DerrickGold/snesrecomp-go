package gsu

import (
	"bytes"
	"strings"
	"testing"
)

// Exercise the generated dispatcher with credit left when RAM ownership
// changes and when a fill is resumed across a page or bank boundary.
func TestPageRestart(t *testing.T) {
	rom := make([]byte, 32768)
	copy(rom[0x20:], []byte{0xa1, 0x7f, 0xa1, 0x80, 0x44, 0}) // IBT R1 twice, LDW R4, STOP
	copy(rom[0x30:], []byte{0x01, 0x01, 0x01, 0})
	roots := []uint32{0x8020, 0x8030, 0x83ff, 0xffff}
	for _, pc := range roots[2:] {
		for k, op := range []byte{0x31, 0xd1, 0x3c, 0xd1, 0} {
			rom[(int(pc)+k)&32767] = op
		}
	}
	p, err := Compile(rom, roots, 32, 0x8031, 0x8032)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	out.WriteString("#define SNESRECOMP_GSU_PROFILE 1\n")
	if err = p.Emit(&out); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "left = fx_op_a0(g, left, arg, 1)") != 1 ||
		strings.Count(out.String(), "goto scalar_a1;") != 2 {
		t.Fatal("identical scalar calls should share a single static destination")
	}
	checkProgram(t, out.Bytes(), "testdata/resume.c")
}
