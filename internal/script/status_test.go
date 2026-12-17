package script

import (
	"strings"
	"testing"
)

func TestCachedNZAcrossBranches(t *testing.T) {
	// LDA #1; BNE right; LDX $02; BRA exit; right: LDY $03; exit: RTS.
	b := fieldBlock(t, 0xa9, 1, 0, 0xd0, 4, 0xa6, 2, 0x80, 2, 0xa4, 3, 0x60)
	if dead := b.deadCachedNZ(); len(dead) != 1 || !dead[0x8200] {
		t.Fatalf("wrong status writes: %v", dead)
	}
	b.fieldGuards()
	code := b.ops[b.head].code
	if strings.Contains(code, "p = ") || !strings.Contains(code, "z = ") || !strings.Contains(code, "n = ") {
		t.Fatal("must drop cached NZ only: " + code)
	}
	// The other arm now executes CMP instead. CMP supplies the live
	// mirrors, but does not overwrite the P bits set by the very first LDA.
	b = fieldBlock(t, 0xa9, 1, 0, 0xd0, 4, 0xa6, 2, 0x80, 2, 0xc5, 3, 0x60)
	if b.deadCachedNZ()[b.head] {
		t.Fatal("lost P on the compare arm")
	}
	// An observable call cannot be crossed, even if it appears to return
	// to an unconditional load. Same for a pure cycle with no overwrite.
	for _, body := range [][]byte{
		{0xa5, 2, 0x20, 0, 0x90, 0xa5, 4, 0x60},
		{0xa5, 2, 0xfc, 0, 0, 0xa5, 4, 0x60},
		{0xa5, 2, 0x80, 0xfe},
		{0xa5, 2, 0x7c, 0, 0, 0xa5, 4, 0x60},
	} {
		b = fieldBlock(t, body...)
		if b.deadCachedNZ()[b.head] {
			t.Fatalf("crossed boundary %x", body)
		}
	}
}
