package codegen

import "testing"

func TestPackedLiterals(t *testing.T) {
	c := NewCompactCatalog()
	if c.literalArgument("0xffffu") != "0xffffu" {
		t.Fatal("default changed")
	}
	c.PackedLiterals = true
	for _, val := range []string{"0", "0xFFu", "0x10000u", "base + 1", "-1", "addr"} {
		if c.literalArgument(val) != val {
			t.Fatalf("wrapped %q", val)
		}
	}
	for _, val := range []string{"0x0100u", "65535", "0xFFFFu"} {
		if c.literalArgument(val) != "sr_compact_literal16("+val+")" {
			t.Fatalf("missed %q", val)
		}
	}
	compileLocality(t, c, `
#include "snesrecomp/game/generated_support.h"
#include "compact_v2.c"
int main(void) {
    static const uint8 data[257]={0};
    for (uint32 i=0;i<65536;i++) if (sr_compact_literal16(i)!=i) return 1;
    for (uint32 j=0;j<257;j++) if (sr_compact_cursor(data+j)!=data+j) return 2;
    return sr_compact_cursor((const uint8 *)(uintptr_t)0x12fful)!=(const uint8 *)(uintptr_t)0x12fful;
}
`, false)
}
