package gsu

import (
	"bytes"
	"slices"
	"testing"
)

func TestDeadPixelReads(t *testing.T) {
	image := make([]byte, 32768)
	var roots []uint32
	add := func(pc uint32, code ...byte) {
		copy(image[pc-0x8000:], code)
		roots = append(roots, pc)
	}
	// Overwritten R0, S/Z replaced by INC.
	add(0x8000, 0xa1, 5, 0xa2, 3, 0x4c, 0x4c, 0x3d, 0x4c, 0xa0, 7, 0xd3, 0)
	// R0 overwritten but S/Z reach STOP.
	add(0x8020, 0xa1, 5, 0x4c, 0x3d, 0x4c, 0xa0, 7, 0)
	// S/Z replaced but R0 is read by ADD.
	add(0x8040, 0x4c, 0x3d, 0x4c, 0xd3, 0x24, 0x50, 0)
	// TO R5 selects the destination, IBT R5 replaces it.
	add(0x8060, 0x4c, 0x15, 0x3d, 0x4c, 0xa5, 0x10, 0xd3, 0)
	// LDW replaces R0 but reads R2. INC R1 replaces S/Z.
	add(0x8080, 0x4c, 0x3d, 0x4c, 0x42, 0xd1, 0)
	// A long region whose short slices must keep the read.
	add(0x80a0, 0xa1, 0, 0xa2, 0, 0x4c, 0x4c, 0x4c, 0x4c, 0x3d, 0x4c, 0xa0, 1, 0xd3, 0xd4, 0xd5, 0)
	// RPIX in the slot of a branch: the region ends there.
	add(0x80c0, 0x3d, 0x05, 0x01, 0x4c, 0xa0, 1, 0xd3, 0)
	var report Report
	candidate := pairCheck(t, image, roots, func(p *Program) {
		p.EnableDeadPixelReads()
		report = p.Report
	}, "")
	want := []uint32{0x8007, 0x8063, 0x8082, 0x80a9}
	if !slices.Equal(report.DeadPixelReads, want) {
		t.Fatalf("dead pixel reads %x, expected %x", report.DeadPixelReads, want)
	}
	if n := bytes.Count(candidate, []byte("sr_gsu_flush_pixels(g);")); n < len(want) {
		t.Fatalf("%d flushes for %d sites", n, len(want))
	}
	// Off by default: the plain translation never drops a read.
	p, err := Compile(image, roots, 4096)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := p.Emit(&out); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out.Bytes(), []byte("sr_gsu_flush_pixels")) || p.Report.DeadPixelReads != nil {
		t.Fatal("dead pixel reads without the option")
	}
}

func TestPixelValueVisibleToROMReader(t *testing.T) {
	image := make([]byte, 32768)
	// The reader at IWT R14 can observe R0 after INC has replaced
	// RPIX's flags, but before IBT replaces R0 itself.
	copy(image, []byte{0x3d, 0x4c, 0xd3, 0xfe, 0, 0, 0xa0, 7, 0})
	p, err := Compile(image, []uint32{0x8000}, 32)
	if err != nil {
		t.Fatal(err)
	}
	p.EnableDeadPixelReads()
	if len(p.Report.DeadPixelReads) != 0 {
		t.Error("RPIX result is visible at ROM callback")
	}
}
