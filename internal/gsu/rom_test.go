package gsu

import (
	"bytes"
	"testing"
)

// A valid bank on entry can only justify an unchecked read until ROMB.
// Exercise both kinds of linked edge, including ROMB in a branch slot and
// a slot selector that would turn the target's GETC into ROMB.
func TestLinearROMLatches(t *testing.T) {
	for _, size := range []int{32768, 2 << 20} {
		rom := make([]byte, size)
		copy(rom, []byte{5, 1, 0x1e, 0x51, 0xef, 5, 1, 0xde, 0x14, 0xef})     // TO R14, ADD R1, GETB, INC R14, GETB R4
		copy(rom[0x20:], []byte{0x3f, 5, 1, 0xdf, 0xde, 0xef})                // ROMB in slot
		copy(rom[0x40:], []byte{5, 1, 0x3f, 0xdf, 0xde, 0xef})                // ALT3 in slot
		copy(rom[0x60:], []byte{0x3f, 0xdf, 0xde, 0xef})                      // linear ROMB
		copy(rom[0x80:], []byte{0x3f, 8, 4, 0xdf, 0xde, 0xef, 0, 0xee, 0xef}) // both arms after a ROMB slot
		copy(rom[0xa0:], []byte{0x3f, 0xdf, 0x3c, 0x4c, 0xde, 0xef})          // bridge to a span
		// The slot uses the prefetched R15 as ROMB. The two destinations
		// select the last valid bank (0x5f) and an invalid one (0x63).
		copy(rom[0xda:], []byte{0xbf, 0x3f, 8, 5, 0xdf, 0xde, 0xef, 0, 0, 0xee, 0xef})
		p, err := Compile(rom, []uint32{0x8000, 0x8020, 0x8040, 0x8060, 0x8080, 0x80a0, 0x80da}, 96)
		if err != nil {
			t.Fatal(err)
		}
		first, target := p.regions[0x8000], p.regions[0x8003]
		if first == nil || len(first.joins) != 1 || target == nil || len(target.edges) != 1 {
			t.Fatal("expected prefix join followed by a direct edge")
		}
		if r := p.regions[0x8040]; r == nil || len(r.edges) != 0 || len(r.joins) != 0 {
			t.Fatal("ALT3 in a slot must not turn a prefix join into an unchecked ROMB")
		}
		for pc, want := range map[uint32]int{0x8020: 1, 0x8060: 1, 0x8080: 2, 0x80a0: 1, 0x80da: 2} {
			r := p.regions[pc]
			if r == nil || len(r.edges) != want || len(r.joins) != 0 || r.late != 0 {
				t.Fatalf("expected %d guarded bank edges at %06x", want, pc)
			}
			var body bytes.Buffer
			r.emit(&body)
			if bytes.Count(body.Bytes(), []byte("g->rombr < 0x60 && ")) != want {
				t.Fatalf("missing bank guard at %06x\n%s", pc, body.String())
			}
		}
		if !p.regions[0x80a0].edges[0].plotBridge {
			t.Fatal("bank edge did not preserve the span bridge")
		}
		var out bytes.Buffer
		out.WriteString("#define SNESRECOMP_GSU_PROFILE 1\n")
		if err = p.Emit(&out); err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(out.Bytes(), []byte("g->romdr = sr_gsu_linear_rom(g);")) {
			t.Fatal("no guarded ROM read emitted")
		}
		checkProgram(t, out.Bytes(), "testdata/rom.c")
	}
}
