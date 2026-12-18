package gsu

import (
	"bytes"
	"strings"
	"testing"
)

// Isolate emitter correctness from the partition heuristics. The two
// populated slots have equal offsets, a sparse hole, a cross-page jump
// and return, partial grants, a hook and separate external entries.
func TestSharedDispatchBody(t *testing.T) {
	image := make([]byte, 32768)
	copy(image, []byte{0xd1, 0xff, 0, 0x8c, 0xd2})
	copy(image[0xc00:], []byte{0xd3, 0xff, 0x10, 0x80, 0xd4})
	copy(image[0x10:], []byte{0xd5, 0xd6})
	copy(image[0x20:], []byte{0xff, 0x20, 0x8c, 1})
	copy(image[0xc20:], []byte{0x41, 0xd7})
	p, err := Compile(image, []uint32{0x8000, 0x8020, 0x9000, 0x9400}, 128, 0x8c00)
	if err != nil {
		t.Fatal(err)
	}
	if !p.usesIndex(p.bias) || p.bias != 0 {
		t.Fatalf("expected indexed layout %+v", p.Report)
	}
	p.owners = map[uint32]uint32{35: 32}
	p.EnableROMStreams()
	var b bytes.Buffer
	if err := p.Emit(&b); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"[0] = page_0020,", "[3] = page_0020,", "case 0x008000:", "case 0x008c00:"} {
		if strings.Count(b.String(), s) != 1 {
			t.Fatalf("expected a unique %q", s)
		}
	}
	if strings.Contains(b.String(), "static unsigned page_0023(") {
		t.Fatal("duplicated page")
	}
	checkProgram(t, b.Bytes(), "testdata/shared_dispatch.c")
}
