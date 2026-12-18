package gsu

import (
	"bytes"
	"strings"
	"testing"
)

func TestAlternateEntries(t *testing.T) {
	rom := make([]byte, 32768)
	copy(rom, []byte{0x08, 5, 0x26, 0x51, 0x28, 0x52, 0x3c, 0xda, 0})
	copy(rom[32:], []byte{0xff, 2, 0x80, 1, 0})
	copy(rom[64:], []byte{0x51, 0x53, 0x36, 0xd6, 0x3c, 0xd6, 0})
	compile := func(roots, hooks []uint32) *Program {
		t.Helper()
		p, err := Compile(rom, roots, 64, hooks...)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	roots := []uint32{0x8000, 0x8020, 0x8040}
	p := compile(roots, nil)
	parent, alt := p.regions[0x8000], p.regions[0x8002]
	if parent == nil || !parent.delayed || !parent.ops[parent.count-1].slot || !parent.exit.with ||
		alt == nil || alt.count != 6 || alt.ops[0].slot || alt.ops[0].operands != (operands{}) ||
		!alt.ops[1].with || alt.ops[1].src != 6 || !alt.linked || p.regions[0x8003] == nil {
		t.Fatal("ordinary arrival must not change the delayed execution or its continuation")
	}
	fill, tail := p.regions[0x8042], p.regions[0x8043]
	if fill == nil || fill.count != 4 || tail == nil || tail.count != 3 || !tail.delayed ||
		p.Report.AlternateRegions != 2 || p.Report.AlternateInstructions != 10 {
		t.Fatalf("missing alternate regions or interrupted fill tail: %+v", p.Report)
	}
	var body bytes.Buffer
	p.regions[0x8040].emit(&body)
	if !strings.Contains(body.String(), "g->r[13] != 0x8042") {
		t.Fatal("link bypasses self-loop helper", body.String())
	}
	if q := compile([]uint32{0x8000}, nil); q.regions[0x8002] != nil {
		t.Fatal("unreferenced slot duplicated")
	}
	if q := compile(roots, []uint32{0x8003, 0x8043}); q.regions[0x8002] != nil || q.Report.AlternateRegions != 0 {
		t.Fatal("alternate paths crossed hooks")
	}
}
