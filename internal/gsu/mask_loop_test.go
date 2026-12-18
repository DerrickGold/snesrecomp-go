package gsu

import (
	"bytes"
	"testing"
)

func TestMaskLoopProof(t *testing.T) {
	const head = 0x8000
	build := func(offset int, value byte, hooks ...uint32) *Program {
		t.Helper()
		cart := make([]byte, 32768)
		copy(cart, []byte{0x50, 12, 3, 1, 0x4c, 0xe1, 0xe6, 8, 0xf7, 0xd1, 0})
		cart[offset] = value
		p, err := Compile(cart, []uint32{head}, 64, hooks...)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, site := range []uint32{0, 1, 3, 4, 5, 6, 7, 9} {
		p := build(10, 0, head+site)
		p.EnableMaskLoops()
		if len(p.Report.MaskLoops) != 0 {
			t.Errorf("skipped hook at offset %d", site)
		}
	}
	for _, m := range [][2]byte{{0, 0x51}, {1, 8}, {2, 1}, {3, 0xd1}, {4, 1}, {5, 0xe2}, {6, 0xe0}, {6, 0xe1}, {6, 0xe2}, {6, 0xee}, {7, 9}, {8, 0xfb}, {9, 1}} {
		p := build(int(m[0]), m[1])
		p.EnableMaskLoops()
		if len(p.Report.MaskLoops) != 0 {
			t.Errorf("accepted mutation %v", m)
		}
	}
	emit := func(first bool) []byte {
		p := build(10, 0)
		if first {
			p.EnableMaskLoops()
		}
		p.EnableLoopComponents()
		p.EnablePairedBranches()
		p.EnableEdgeLocals()
		p.EnableMaskLoops()
		var out bytes.Buffer
		if err := p.Emit(&out); err != nil {
			t.Fatal(err)
		}
		if len(p.Report.MaskLoops) != 1 || bytes.Count(out.Bytes(), []byte("SR_GSU_WORK_MASK")) != 1 {
			t.Fatal("mask pass lost or duplicated")
		}
		return out.Bytes()
	}
	if !bytes.Equal(emit(true), emit(false)) {
		t.Fatal("pass ordering changed mask execution")
	}
}
