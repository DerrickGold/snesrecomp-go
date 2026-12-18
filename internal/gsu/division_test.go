package gsu

import (
	"bytes"
	"slices"
	"testing"
)

func divisionCode(d, q byte) []byte {
	return []byte{0x60 | d, 0x0c, 6, 1, 0x20 | q, 4, 0x3c, 4, 0,
		0x50 | d, 0x20 | q, 0x50 | q, 0x3c, 4, 0}
}

func TestDivisionRecognition(t *testing.T) {
	check := func(code []byte, want bool, hooks ...uint32) {
		t.Helper()
		data := make([]byte, 32768)
		copy(data, code)
		p, err := Compile(data, []uint32{0}, 64, hooks...)
		if err != nil {
			t.Fatal(err)
		}
		if (len(p.Report.DivisionLoops) != 0) != want {
			t.Fatalf("code % x hooks %x: division loops %x", code, hooks, p.Report.DivisionLoops)
		}
	}
	for d := byte(0); d < 16; d++ {
		for q := byte(0); q < 16; q++ {
			check(divisionCode(d, q), d > 0 && q > 0 && d < 12 && q < 12 && d != q)
		}
	}
	for n := range divisionCode(2, 3) {
		code := divisionCode(2, 3)
		if n != 2 { // branch literal is not an instruction
			check(code, n == 8 || n == 14, uint32(n))
		}
		code[n] ^= 1
		check(code, n == 8 || n == 14)
	}
}

func TestDivisionDifferential(t *testing.T) {
	data := make([]byte, 65536)
	// WITH R15, TO R13 links directly to the loop with a stale stored PC.
	// The second loop crosses a dispatch boundary in a different bank.
	copy(data[0x1fe:], []byte{0x2f, 0x1d})
	copy(data[0x200:], divisionCode(2, 3))
	copy(data[0x83fa:], divisionCode(11, 1))
	p, err := Compile(data, []uint32{0x81fe, 0x183fa}, 64)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Report.DivisionLoops, []uint32{0x8200, 0x183fa}) || !p.regions[0x8200].linked {
		t.Fatalf("expected two division loops and a linked entry: %+v", p.Report)
	}
	var out bytes.Buffer
	out.WriteString("#define SNESRECOMP_GSU_PROFILE 1\n")
	if err := p.Emit(&out); err != nil {
		t.Fatal(err)
	}
	checkProgram(t, out.Bytes(), "testdata/division.c")
}
