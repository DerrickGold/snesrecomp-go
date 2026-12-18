#define SNESRECOMP_GSU_PROFILE 1
#include "snesrecomp/gsu.h"
#include <assert.h>
#include <string.h>

static uint8_t ram[2][32768];
static unsigned offers, reads, dispatches, entries;
static bool accept;

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    (void)count;
    if (pc == 0x8005 && kind == SR_GSU_WORK_DISPATCH) ++dispatches;
    if (pc == 0x8005 && kind == SR_GSU_WORK_REGION) ++entries;
}

static uint8_t read_byte(void *ctx, uint32_t offset) {
    (void)ctx;
    ++reads;
    return (uint8_t)(offset ^ 0xab);
}

static unsigned hook(void *ctx, SrGsu *g, unsigned budget) {
    (void)ctx;
    assert(budget && g->pc == 0x8007 && g->r[15] == 0x8008);
    ++offers;
    if (!accept) {
        g->r[11] = 0; // Must be discarded.
        return 0;
    }
    ++g->pc;
    ++g->r[15];
    return 1;
}

static void init(SrGsu *g, SrGsu *ref, unsigned pc, unsigned link, unsigned mode) {
    memset(ram, 0, sizeof ram);
    ram[0][2] = ram[1][2] = 0x55;
    ram[0][3] = ram[1][3] = 0xaa;
    assert(sr_gsu_init(g, &g_sr_gsu_program, ram[0], sizeof ram[0], read_byte, NULL));
    sr_gsu_set_region_hook(g, hook, NULL);
    accept = mode & 1;
    g->scmr = SR_GSU_RON | (mode & 2 ? SR_GSU_RAN : 0);
    g->sfr = SR_GSU_GO | SR_GSU_C | SR_GSU_V | (mode & 4 ? SR_GSU_Z : SR_GSU_S);
    g->pc = pc;
    g->r[15] = pc + 1;
    g->r[11] = link;
    g->r[0] = mode & 4 ? 0x7f80 : 0x1234;
    g->r[1] = 2;
    g->r[2] = 0xffff;
    g->r[3] = 4;
    g->r[14] = 0x0123;
    memcpy(ref, g, sizeof *ref);
    ref->ram = ram[1];
}

// No two-instruction block runs with a one-instruction grant. Compare after
// both the first arbitrary boundary (including the slot) and a resumed grant.
static void compare(SrGsu *g, SrGsu *ref, unsigned budget) {
    offers = reads = 0;
    unsigned n = 0;
    while (n < budget && sr_gsu_step(ref, 1)) ++n;
    unsigned expected_offers = offers, expected_reads = reads;
    offers = reads = dispatches = entries = 0;
    assert(sr_gsu_step(g, budget) == n);
    assert(offers == expected_offers && reads == expected_reads);
    ref->ram = g->ram;
    assert(!memcmp(g, ref, sizeof *g) && !memcmp(ram[0], ram[1], sizeof ram[0]));
    ref->ram = ram[1];
}

int main(void) {
    SrGsu g, ref;
    for (unsigned mode = 0; mode < 8; ++mode) {
        for (unsigned first = 0; first < 25; ++first) {
            for (unsigned call = 0x8000; call <= 0x8040; call += 0x20) {
                init(&g, &ref, call, 0xdead, mode);
                compare(&g, &ref, first);
                if (call == 0x8000 && (mode & 2)) {
                    // The return finishes at 7. With 8 the LDW runs alone.
                    // At 9 the guarded continuation retires without dispatch.
                    if (first == 7) assert(g.pc == 0x8005 && g.r[15] == 0x8006);
                    if (first == 8) assert(dispatches == 1 && entries == 0);
                    if (first >= 9) assert(dispatches == 0 && entries == 1);
                    if (first >= 10) assert(offers == 1);
                }
                g.scmr |= SR_GSU_RAN;
                ref.scmr |= SR_GSU_RAN;
                compare(&g, &ref, 23);
                assert(!g.fault);
            }
        }
    }

    // Enter each return independently. R11 can designate another candidate,
    // an unpredicted target, the hook, a hole, or a different dispatch page.
    static const unsigned links[] = {0x8005, 0x8025, 0x8045, 0x8060, 0x8007, 0x8010, 0x8500};
    for (unsigned pc = 0x8083; pc <= 0x8086; pc += 3) {
        for (unsigned i = 0; i < sizeof links / sizeof *links; ++i) {
            for (unsigned first = 0; first <= 10; ++first) {
                init(&g, &ref, pc, links[i], 2);
                compare(&g, &ref, first);
                compare(&g, &ref, 12);
                if (links[i] == 0x8060) assert(!g.fault && g.r[7] == 1);
                if (links[i] == 0x8010 || links[i] == 0x8500)
                    assert(g.fault == SR_GSU_MISSING_CODE && g.fault_pc == links[i]);
            }
        }
        init(&g, &ref, pc, 0x8005, 2);
        g.sfr |= SR_GSU_ALT1;
        ref.sfr |= SR_GSU_ALT1; // LJMP must use the scalar bank change.
        compare(&g, &ref, 12);
        assert(g.pbr == 5 && g.fault == SR_GSU_MISSING_CODE);
    }
}
