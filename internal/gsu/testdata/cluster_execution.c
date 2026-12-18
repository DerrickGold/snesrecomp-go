#define SNESRECOMP_GSU_PROFILE 1
#include "snesrecomp/gsu.h"
#include <assert.h>
#include <string.h>

extern const int clustered;
static uint8_t ram[2][32768];
static unsigned pages, callee_dispatches, regions, scalar, offers;
static bool accept;

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    if (kind == SR_GSU_WORK_PAGE) ++pages;
    if (kind == SR_GSU_WORK_DISPATCH && pc == 0x8c00) ++callee_dispatches;
    if (kind == SR_GSU_WORK_SCALAR || kind == SR_GSU_WORK_HOOK) scalar += count;
    if (kind == SR_GSU_WORK_REGION && (pc == 0x8000 || pc == 0x8c00)) ++regions;
}

static uint8_t read_byte(void *ctx, uint32_t offset) {
    (void)ctx; (void)offset;
    assert(0 && "unexpected ROM read");
    return 0;
}

static unsigned marked_nop(void *ctx, SrGsu *g, unsigned budget) {
    (void)ctx;
    ++offers;
    assert(offers == 1 && budget && g->pc == 0x8007 && g->r[11] == 0x8006);
    assert(g->r[0] == 0xaa55 && g->ram[4] == 0x55 && g->ram[5] == 0xaa);
    if (!accept) {
        g->r[11] = 0; // declined edits must be discarded
        return 0;
    }
    ++g->pc;
    ++g->r[15];
    return 1;
}

// At one instruction per grant this graph takes only scalar and hook paths.
// Compare every register, flag, latch, queued pixel, fault, RAM byte and offer.
static unsigned compare(SrGsu *g, SrGsu *ref, unsigned budget) {
    scalar = offers = 0;
    unsigned n = 0;
    while (n < budget && sr_gsu_step(ref, 1)) ++n;
    assert(scalar == n);
    unsigned expected = offers;
    offers = pages = callee_dispatches = regions = 0;
    assert(sr_gsu_step(g, budget) == n && offers == expected);
    ref->ram = g->ram;
    assert(!memcmp(g, ref, sizeof *g) && !memcmp(ram[0], ram[1], sizeof ram[0]));
    ref->ram = ram[1];
    return n;
}

static void start(SrGsu *g, SrGsu *ref, unsigned pc, unsigned target, bool granted) {
    memset(ram, 0, sizeof ram);
    for (int i = 0; i < 2; ++i) {
        ram[i][2] = 0x55;
        ram[i][3] = 0xaa;
    }
    assert(sr_gsu_init(g, &g_sr_gsu_program, ram[0], sizeof ram[0], read_byte, NULL));
    sr_gsu_set_region_hook(g, marked_nop, NULL);
    g->scmr = SR_GSU_RON | (granted ? SR_GSU_RAN : 0);
    g->sfr = SR_GSU_GO | SR_GSU_Z | SR_GSU_V | SR_GSU_C;
    g->pc = pc;
    g->r[15] = pc + 1;
    g->r[11] = target;
    g->r[0] = 0x7400;
    g->r[1] = 2;
    g->r[2] = 0xffff;
    g->r[3] = 4;
    g->r[4] = 0x7fff;
    memcpy(ref, g, sizeof *ref);
    ref->ram = ram[1];
}

int main(void) {
    SrGsu g, ref;
    for (unsigned mode = 0; mode < 4; ++mode) {
        accept = mode & 1;
        bool granted = mode & 2;
        for (unsigned first = 0; first <= 13; ++first) {
            start(&g, &ref, 0x8000, 0xdead, granted);
            unsigned limit = granted ? 12 : 7;
            assert(compare(&g, &ref, first) == (first < limit ? first : limit));
            if (first == 13) {
                assert(pages == (clustered ? 1u : 3u));
                if (granted) {
                    assert(regions == 2);
                    assert(callee_dispatches == (clustered ? 0u : 1u));
                }
            }
            if (!granted && first >= 7) {
                assert(g.pc == 0x8005 && g.r[11] == 0x8006 && !g.fault);
                assert(!compare(&g, &ref, 12)); // still waiting on the LDW
            }
            g.scmr |= SR_GSU_RAN;
            ref.scmr |= SR_GSU_RAN;
            compare(&g, &ref, 12);
            assert(g.instructions == 12 && !g.fault && (g.sfr & SR_GSU_IRQ));
            assert(g.r[4] == 0x8000 && g.r[11] == 0x8006);
        }
    }

    // A dynamic arrival is free to return elsewhere, including a missing
    // case in the paired caller, a hole, another member or a third page.
    static const unsigned targets[] = {0x8010, 0x8400, 0x8c10, 0x9000};
    for (unsigned i = 0; i < sizeof targets / sizeof *targets; ++i) {
        start(&g, &ref, 0x8c00, targets[i], true);
        compare(&g, &ref, 12);
        if (i < 2)
            assert(g.fault == SR_GSU_MISSING_CODE && g.fault_pc == targets[i]);
        else
            assert(!g.fault && (g.sfr & SR_GSU_IRQ) && g.r[i == 2 ? 5 : 7] == 1);
    }
}
