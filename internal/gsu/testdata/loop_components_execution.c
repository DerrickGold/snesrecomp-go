#define SNESRECOMP_GSU_PROFILE 1
#include "snesrecomp/gsu.h"
#include <assert.h>
#include <stdio.h>
#include <string.h>

extern const unsigned starts[], expectForward;
static uint8_t ram[2][131072];
static unsigned scalar, regions, stalls, faults, forwarded;

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    if (kind == SR_GSU_WORK_SCALAR) scalar += count;
    if (kind == SR_GSU_WORK_LOCAL && pc == 0x8000) ++forwarded;
    if (kind == SR_GSU_WORK_REGION) regions |= 1u << ((pc - 0x8000u) / 64u);
}

/* Preserve each read site, including R14 wrap and the not-yet-updated
 * ROM latch. PC, R15 and selectors can be deferred within native regions. */
typedef struct {
    SrGsu g;
    unsigned reads;
    struct {
        uint32_t addr;
        uint16_t r[15], ramaddr;
        uint8_t flags, rombr, rambr, romdr;
    } event[8];
} Device;

static uint8_t observe(void *ctx, uint32_t addr) {
    Device *d = ctx;
    unsigned n = d->reads++;
    assert(n < 8);
    d->event[n].addr = addr;
    memcpy(d->event[n].r, d->g.r, sizeof d->event[n].r);
    d->event[n].ramaddr = d->g.ramaddr;
    d->event[n].flags = (uint8_t)d->g.sfr;
    d->event[n].rombr = d->g.rombr;
    d->event[n].rambr = d->g.rambr;
    d->event[n].romdr = d->g.romdr;
    return (uint8_t)(addr ^ (addr >> 8) ^ n);
}

static void run(unsigned pc, unsigned seed, unsigned first, unsigned grants) {
    Device a = {0}, b;
    for (unsigned i = 0; i < 2; ++i) {
        memset(ram[i], 0x5a + seed, 65536);
        memset(ram[i] + 65536, 0xb3 - seed, 65536);
    }
    SrGsu *g = &a.g;
    assert(sr_gsu_init(g, &g_sr_gsu_program, ram[0], sizeof ram[0], observe, &a));
    g->pc = pc;
    g->r[15] = pc + 1;
    g->scmr = grants;
    g->sfr = SR_GSU_GO | (seed & 1u ? SR_GSU_C : SR_GSU_Z);
    g->r[0] = seed & 1u ? 0xffff : 0x1234;
    g->r[1] = 1;
    g->r[2] = 0x7fff;
    g->r[3] = (seed == 1 || seed == 7) ? 0x60 : 0x41;
    g->r[4] = 0xffff;
    g->r[5] = seed & 1u;
    g->r[6] = 3;
    g->r[7] = 0x8001;
    g->r[14] = seed & 1u ? 0xffff : 0x7ffe;
    g->romdr = 0xca;
    if (seed & 2u) {
        g->src = 2;
        g->dst = 7;
        g->sfr |= SR_GSU_WITH;
    }
    if (seed & 4u) g->sfr |= SR_GSU_ALT1;
    memcpy(&b, &a, sizeof b);

    /* Compare at the exact cut and again after restoring both grants.
     * One instruction per call prevents the oracle taking a cycle. */
    for (unsigned pass = 0; pass < 2; ++pass) {
        unsigned budget = pass ? 128 : first;
        unsigned used = sr_gsu_step(g, budget);
        b.g.ram = ram[1];
        b.g.context = &b;
        scalar = 0;
        unsigned n = 0;
        while (n < budget && sr_gsu_step(&b.g, 1)) ++n;
        b.g.ram = ram[0];
        b.g.context = &a;
        if (n != scalar || used != n || memcmp(&a, &b, sizeof a) ||
            memcmp(ram[0], ram[1], sizeof ram[0])) {
            fprintf(stderr, "entry %04x seed %u grants %x first %u pass %u retired %u/%u "
                    "scalar %u pc %04x/%04x reads %u/%u\n", pc, seed, grants, first,
                    pass, used, n, scalar, g->pc, b.g.pc, a.reads, b.reads);
            assert(0);
        }
        if (!pass && used < budget && (g->sfr & SR_GSU_GO) && !g->fault) ++stalls;
        g->scmr = b.g.scmr = SR_GSU_RON | SR_GSU_RAN;
    }
    if (g->fault) {
        assert(g->fault == SR_GSU_BAD_BANK && g->fault_pc == 0x8088);
        ++faults;
    } else assert(g->sfr & SR_GSU_IRQ);
}

int main(void) {
    for (unsigned i = 0; starts[i]; ++i) {
        for (unsigned seed = 0; seed < 8; ++seed) {
            for (unsigned first = 0; first <= 24; ++first)
                run(starts[i], seed, first, SR_GSU_RON | SR_GSU_RAN);
            run(starts[i], seed, 32, SR_GSU_RON);
            run(starts[i], seed, 32, SR_GSU_RAN);
        }
    }
    assert(regions == 15 && stalls && faults);
    assert(!!forwarded == expectForward);
}
