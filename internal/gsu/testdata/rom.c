#include "snesrecomp/gsu.h"
#include <assert.h>
#include <stddef.h>
#include <string.h>

static uint8_t ram[32768];
static unsigned reads, dispatches;
static uint32_t offsets[2];

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    (void)pc;
    (void)count;
    if (kind == SR_GSU_WORK_DISPATCH) ++dispatches;
}

static uint8_t observe(void *ctx, uint32_t offset) {
    assert(ctx == ram && reads < 2);
    offsets[reads++] = offset;
    return reads == 1 ? 0xa5 : 0x39;
}

static SrGsu begin(uint16_t pc) {
    SrGsu g;
    assert(sr_gsu_init(&g, &g_sr_gsu_program, ram, sizeof ram, observe, ram));
    g.pc = pc;
    g.r[15] = pc + 1;
    g.sfr = SR_GSU_GO;
    g.scmr = SR_GSU_RON | SR_GSU_RAN;
    g.romdr = 0xd3;
    reads = 0;
    return g;
}

/* Compare the optimized chain with scalar issue at each possible grant
 * boundary. The bank check must cover both branch arms and the optional
 * direct span before any further latch. */
struct edge {
    uint16_t pc, latch;
    bool taken;
    unsigned full;
};

static void check_edge(struct edge e, unsigned src, unsigned budget) {
    uint8_t expected[sizeof ram];
    SrGsu g = begin(e.pc), ref;
    g.r[0] = src;
    g.r[1] = 11;
    g.r[12] = 3;
    g.r[13] = 0x80a2;
    g.r[14] = 0x7fff;
    g.colr = 3;
    g.sfr |= SR_GSU_V | SR_GSU_C | (e.taken ? 0 : SR_GSU_Z);
    memcpy(&ref, &g, sizeof ref);
    memset(ram, 0xa5, sizeof ram);
    unsigned used = 0;
    while (used < budget && sr_gsu_step(&ref, 1)) ++used;
    const unsigned calls = reads;
    const uint32_t offset = offsets[0];
    memcpy(expected, ram, sizeof ram);
    memset(ram, 0xa5, sizeof ram);
    reads = dispatches = 0;
    assert(sr_gsu_step(&g, budget) == used);
    assert(!memcmp(&ref, &g, sizeof g));
    assert(!memcmp(expected, ram, sizeof ram));
    assert(reads == calls && (!reads || (reads == 1 && offsets[0] == offset)));
    if (budget == e.full) {
        const unsigned bank = (e.pc == 0x80da ? e.latch : src) & 127;
        assert(g.rombr == bank);
        if (bank < 0x60) {
            assert(!g.fault && reads == 1 && dispatches == 1);
        } else {
            assert(g.fault == SR_GSU_BAD_BANK && !reads && dispatches > 1);
            assert(g.fault_pc == e.latch);
        }
    }
}

int main(void) {
    const struct edge cases[] = {
        {0x8020, 0x8024, true, 5}, {0x8060, 0x8062, false, 4},
        {0x8080, 0x8087, true, 5}, {0x8080, 0x8084, false, 5},
        {0x80a0, 0x80a4, false, 10},
        {0x80da, 0x80e3, true, 6}, {0x80da, 0x80df, false, 6},
    };
    for (unsigned i = 0; i < sizeof cases / sizeof cases[0]; ++i)
        for (unsigned src = 0; src < 256; ++src)
            for (unsigned budget = 0; budget <= cases[i].full; ++budget)
                check_edge(cases[i], src, budget);

    /* Cross both the half-bank mirror and the full address wrap. Check
     * every scheduling split and the two actual reads in guest order. */
    for (unsigned bank = 0; bank < 0x60; ++bank) {
        for (unsigned split = 0; split <= 8; ++split) {
            SrGsu g = begin(0x8000);
            const unsigned width = bank < 0x40 ? 32768 : 65536;
            g.rombr = bank;
            g.r[1] = width - 1;
            assert(sr_gsu_step(&g, split) == split);
            assert(sr_gsu_step(&g, 8 - split) == 8 - split);
            assert(!g.fault && reads == 2 && g.pc == 0x800a);
            assert(offsets[0] == ((bank+1)*width-1) % g.program->rom_size);
            assert(offsets[1] == bank*width % g.program->rom_size);
            assert(g.r[0] == 0xa5 && g.r[4] == 0x39 && g.romdr == 0x39);
            assert(g.r[14] == (uint16_t)width);
        }
    }
    /* Changing to an invalid bank must fault at the consuming R14 write,
     * without fetching a byte or disturbing the previous latch. */
    for (unsigned i = 0; i < 3; ++i) {
        SrGsu g = begin(0x8020 + i*32);
        g.r[0] = 0x60;
        assert(sr_gsu_step(&g, 8) == (i < 2 ? 4 : 3));
        assert(g.fault == SR_GSU_BAD_BANK && g.fault_pc == (i < 2 ? 0x8024 + i*32 : 0x8062));
        assert(g.rombr == 0x60 && g.r[14] == 1 && !reads && g.romdr == 0xd3);
    }
}
