package gsu

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// LOOP/PLOT may finish a larger counted loop or draw a horizontal span.
// The same code must do both, even when entering through adjacent one-op
// blocks. Check retirements as well as results to catch accidental fallback.
func TestLinkedPlotTail(t *testing.T) {
	rom := make([]byte, 32768)
	copy(rom, []byte{0x2f, 0x1d, 0xd4, 0xef, 0x3c, 0x4c}) // R13 = 8002, INC, GETB, LOOP, PLOT
	roots := []uint32{0x8000, 0x8002, 0x8003, 0x8004}
	p, err := Compile(rom, roots, 16)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	out.WriteString("#define SNESRECOMP_GSU_PROFILE 1\n")
	if err = p.Emit(&out); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "tails.c")
	if err = os.WriteFile(src, []byte(`
#include "snesrecomp/gsu.h"
#include <assert.h>
#include <string.h>

static unsigned retired[SR_GSU_WORK_KINDS], dispatches;
void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g; (void)pc;
    retired[kind] += count;
    if (kind == SR_GSU_WORK_DISPATCH) ++dispatches;
}
static uint8_t unused(void *ctx, uint32_t addr) {
    (void)ctx; (void)addr;
    assert(0);
    return 0;
}

int main(void) {
    static uint8_t ram[32768];
    for (unsigned self = 0; self <= 1; ++self) {
        const unsigned total = self ? 8 : 14;
        for (unsigned split = 0; split <= total; ++split) {
            SrGsu g;
            assert(sr_gsu_init(&g, &g_sr_gsu_program, ram, sizeof ram, unused, NULL));
            g.sfr = SR_GSU_GO | SR_GSU_V;
            g.scmr = SR_GSU_RON | SR_GSU_RAN;
            g.r[1] = 2;
            g.r[4] = 0xfffe;
            g.r[12] = 3;
            g.r[13] = 0x8004;
            g.pc = self ? 0x8002 : 0x8000;
            g.r[15] = g.pc + 1;
            g.romdr = 0x5a;
            g.colr = 1;
            dispatches = 0;
            memset(retired, 0, sizeof retired);
            assert(sr_gsu_step(&g, split) == split);
            assert(sr_gsu_step(&g, total - split) == total - split);
            assert(!g.fault && !g.jump && g.pc == 0x8006 && g.r[15] == 0x8007);
            assert(g.r[0] == 0x5a && g.r[1] == 5 && !g.r[12]);
            assert(g.r[4] == (self ? 0xffff : 1));
            assert(g.sfr == (SR_GSU_GO | SR_GSU_Z | SR_GSU_V));
            if (!split) {
                assert(retired[SR_GSU_WORK_REGION] == (self ? 2 : 14));
                assert(retired[SR_GSU_WORK_PLOT] == (self ? 6 : 0));
                assert(dispatches == (self ? 2 : 1));
            }
        }
    }
}
`), 0600); err != nil {
		t.Fatal(err)
	}
	checkProgram(t, out.Bytes(), src)
}

func TestBridgeBarriers(t *testing.T) {
	rom := make([]byte, 32768)
	copy(rom, []byte{0xd1, 0xd2, 0xd3})         // Hook blocks a chain.
	copy(rom[0x10:], []byte{0x3d, 0x51, 0x62})  // Live ALT selector.
	copy(rom[0x20:], []byte{0x9f, 0x04, 0x51})  // Pre-existing Q15 path.
	copy(rom[0x30:], []byte{0x3c, 0x4c})        // Hooked PLOT delay slot.
	copy(rom[0x3ff:], []byte{0xd1, 0xd2, 0xd3}) // Next page.
	roots := []uint32{0x8000, 0x8010, 0x8011, 0x8020, 0x8021, 0x8030, 0x83ff, 0x8400}
	p, err := Compile(rom, roots, 32, 0x8001, 0x8031)
	if err != nil {
		t.Fatal(err)
	}
	for _, pc := range []uint32{0x8000, 0x8010, 0x8020, 0x8030, 0x83ff} {
		if p.regions[pc] != nil {
			t.Errorf("unexpected bridge at %06x", pc)
		}
	}
}
