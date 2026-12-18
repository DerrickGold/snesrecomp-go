#include "snesrecomp/gsu.h"
#include <assert.h>
#include <string.h>

static uint8_t ram[2][32768];
static uint8_t no_read(void *context, uint32_t offset) {
    (void)context;
    (void)offset;
    assert(0);
    return 0;
}

/* One-instruction slices necessarily use scalar issue. Compare the state
 * after every possible budget break, including after LOOP but before PLOT. */
static void compare(uint16_t pc, unsigned count, unsigned budget, unsigned which) {
    SrGsu g;
    memset(ram, 0xa5, sizeof ram);
    assert(sr_gsu_init(&g, &g_sr_gsu_program, ram[0], sizeof ram[0], no_read, NULL));
    g.scmr = SR_GSU_RON | SR_GSU_RAN | 0x21;
    g.sfr = SR_GSU_GO | SR_GSU_WITH | SR_GSU_ALT1 | SR_GSU_V;
    g.src = 3;
    g.dst = 8;
    g.colr = 0xcd;
    g.por = 2;
    g.r[1] = 65523;
    g.r[2] = 123;
    g.r[12] = count;
    g.r[13] = pc;
    g.r[15] = pc+1;
    g.pc = pc;
    if (which == 1) g.scmr &= ~SR_GSU_RAN;
    if (which == 2) g.r[13] = 0x8200;
    if (which == 3) { g.jump = true; g.r[15] = 0x8200; }
    if (which == 4) { g.pbr = 1; g.r[15] = 0x8200; }
    SrGsu scalar = g;
    scalar.ram = ram[1];
    unsigned n = 0;
    while (n < budget && sr_gsu_step(&scalar, 1)) ++n;
    assert(sr_gsu_step(&g, budget) == n);
    assert(!g.fault && !scalar.fault && g.instructions == scalar.instructions);
    assert(g.pc == scalar.pc && g.sfr == scalar.sfr && g.pbr == scalar.pbr);
    assert(g.jump == scalar.jump && g.src == scalar.src && g.dst == scalar.dst);
    assert(!memcmp(g.r, scalar.r, sizeof g.r));
    for (unsigned i = 0; i < 2; ++i) {
        assert(g.pixels[i].block == scalar.pixels[i].block);
        assert(g.pixels[i].pending == scalar.pixels[i].pending);
        assert(!memcmp(g.pixels[i].colors, scalar.pixels[i].colors, 8));
    }
    assert(!memcmp(ram[0], ram[1], sizeof ram[0]));
}

int main(void) {
    const unsigned counts[] = {0, 1, 2, 7, 8, 33, 128, 32769, 65535};
    for (unsigned c = 0; c < sizeof counts / sizeof counts[0]; c++)
        for (unsigned budget = 1; budget <= 67; ++budget)
            for (unsigned edge = 0; edge <= 4; ++edge)
                compare(0x80ff, counts[c], budget, edge);
    compare(0x80ff, 0, 131073, 0);
    compare(0xffff, 4, 9, 0);
}
