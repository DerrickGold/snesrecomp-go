#include "snesrecomp/gsu.h"
#include <assert.h>
#include <stdio.h>
#include <string.h>

static uint8_t ram[2][131072];
static unsigned hits, work, dispatch;

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    (void)pc;
    if (kind == SR_GSU_WORK_DISPATCH) ++dispatch;
    work += count;
    if (kind == SR_GSU_WORK_MASK) ++hits;
}

static uint8_t no_read(void *context, uint32_t offset) {
    (void)context;
    (void)offset;
    assert(0);
    return 0;
}

/* Compare at the first grant boundary and after resuming with both buses.
 * A one-instruction grant cannot consume even the shortest loop arm. */
static void run(unsigned i, unsigned seed, unsigned cut, unsigned mode) {
    static const uint16_t masks[] = {0x935b, 0, 0xffff, 0x8001};
    static const uint16_t counts[] = {17, 1, 0, 0xffff};
    SrGsu g, ref;
    memset(ram, 0xa5 ^ seed, sizeof ram);
    assert(sr_gsu_init(&g, &g_sr_gsu_program, ram[0], 32768u << (seed % 3), no_read, NULL));
    g.pc = 0x8000 + i * 16;
    g.sfr = SR_GSU_GO | SR_GSU_C | SR_GSU_V;
    g.scmr = SR_GSU_RAN | SR_GSU_RON | (seed & 7) | ((seed & 8) << 2);
    g.scbr = 0xff;
    g.colr = 0xed;
    g.r[0] = masks[seed >> 2];
    g.r[1] = seed & 1 ? 1 : 0xfffe;
    g.r[2] = 0xf8 + seed;
    g.r[3 + i] = counts[seed >> 2];
    g.r[12] = 0xf00d;
    if (seed & 1) {
        g.r[1] += 8;
        sr_gsu_plot(&g);
        g.r[1] -= 8;
        sr_gsu_plot(&g);
    }
    g.por = seed ^ 2;
    g.colr = (seed & 4) ? 0 : 0x3b;
    switch (mode) {
        case 1: g.src = 12; g.dst = 13; g.sfr |= SR_GSU_WITH; break;
        case 2: g.sfr |= SR_GSU_ALT1; break;
        case 3: g.scmr &= ~SR_GSU_RAN; break;
        case 4: g.pc += 4; g.sfr |= SR_GSU_ALT1; break; /* RPIX */
        case 5: g.pc += 6; break; /* direct counter entry */
    }
    g.r[15] = g.pc + 1;
    memcpy(&ref, &g, sizeof ref);
    for (unsigned pass = 0; pass < 2; ++pass) {
        unsigned budget = pass ? 160 : cut;
        ref.ram = ram[1];
        hits = 0;
        unsigned n = 0;
        while (n < budget && sr_gsu_step(&ref, 1)) ++n;
        assert(!hits);
        ref.ram = ram[0];
        work = dispatch = 0;
        unsigned used = sr_gsu_step(&g, budget);
        if (used != n || work != n || g.fault || memcmp(&g, &ref, sizeof g) ||
            memcmp(ram[0], ram[1], sizeof ram[0])) {
            fprintf(stderr, "loop %u seed %u cut %u mode %u pass %u retired %u/%u work %u\n",
                    i, seed, cut, mode, pass, used, n, work);
            assert(0);
        }
        // One dispatch into the loop and one into STOP. Its two
        // intervening increments must use the compiled continuation.
        if (!mode && !seed && !pass && cut == 160)
            assert(hits && dispatch == 2 && (g.sfr & SR_GSU_IRQ));
        g.scmr = ref.scmr = g.scmr | SR_GSU_RAN;
    }
}

int main(void) {
    for (unsigned i = 0; i < 9; ++i)
        for (unsigned seed = 0; seed < 16; ++seed) {
            for (unsigned cut = 0; cut <= 24; ++cut) run(i, seed, cut, 0);
            for (unsigned mode = 0; mode <= 5; ++mode) run(i, seed, 160, mode);
        }
}
