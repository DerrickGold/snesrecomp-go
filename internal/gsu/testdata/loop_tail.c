#include "snesrecomp/gsu.h"
#include <assert.h>
#include <stdio.h>
#include <string.h>

extern const unsigned tails[][3];
static uint8_t ram[2][131073];
static unsigned localized_index, work, iterations, entry;

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    work += count;
    if (kind == SR_GSU_WORK_LOOP_TAIL) {
        assert(!count && pc == entry);
        ++iterations;
    }
    /* The diamond's R7 advance is a final write in its ordinary block. */
    if (kind == SR_GSU_WORK_LOCAL && pc == tails[0][0] + 1) ++localized_index;
}

typedef struct {
    SrGsu g;
    uint32_t reads, observed;
} Device;

static uint8_t observe(void *context, uint32_t offset) {
    Device *d = context;
    ++d->reads;
    d->observed = d->observed * 31 + d->g.sfr;
    d->observed = d->observed * 31 + d->g.ramaddr;
    for (unsigned j = 0; j < 15; ++j)
        d->observed = d->observed * 31 + d->g.r[j];
    return (uint8_t)offset;
}

static void run(unsigned i, unsigned seed, unsigned budget, unsigned mode) {
    Device a = {0}, b;
    SrGsu *g = &a.g;
    unsigned size = 32768u << (seed % 3);
    memset(ram, 0xa5 ^ (seed * 17), sizeof ram);
    assert(sr_gsu_init(g, &g_sr_gsu_program, ram[0] + 1, size, observe, &a));
    g->pc = entry = tails[i][0];
    g->scmr = SR_GSU_RON | SR_GSU_RAN;
    g->sfr = SR_GSU_GO | ((seed * 2) & 30);
    g->rambr = seed & 1;
    g->ramaddr = 0xffff;
    for (unsigned j = 0; j < 12; ++j)
        g->r[j] = 0x7ffa + seed * 0xcab5 + j * 0x4223;
    g->r[7] = 0x7ffd + (seed & 7);
    g->r[8] = (seed & 2) ? g->r[7] : 0xfffd + (seed & 7);
    g->r[12] = (seed & 4) ? 0 : 5;
    g->r[13] = tails[i][1];
    g->r[14] = 0xfffd;
    switch (mode) {
        case 1: g->r[12] = 1; break;
        case 2: g->r[13] = 0x83f0; break;
        case 3: g->scmr &= ~SR_GSU_RAN; break;
        case 4: g->scmr &= ~SR_GSU_RON; break;
        case 5: g->rombr = 0x60; break;
        case 6: g->pc += 7; break;  /* enter one arm directly */
        case 7: g->pc += 11; break; /* enter the join directly */
        case 8: g->sfr |= SR_GSU_ALT1; break;
        case 9: g->jump = true; break;
    }
    g->r[15] = g->pc + 1;
    memcpy(&b, &a, sizeof b);
    b.g.ram = ram[1] + 1;
    b.g.context = &b;
    unsigned n = 0;
    while (n < budget && sr_gsu_step(&b.g, 1)) ++n;
    localized_index = work = iterations = 0;
    assert(sr_gsu_step(g, budget) == n);
    assert(work == n);
    b.g.ram = g->ram;
    b.g.context = &a;
    if (memcmp(&a, &b, sizeof a) || memcmp(ram[0], ram[1], sizeof ram[0])) {
        fprintf(stderr, "case %u seed %u budget %u mode %u\n", i, seed, budget, mode);
        assert(0);
    }
    if (mode <= 5)
        assert(!!iterations == (!mode && budget >= tails[i][2]));
    if (!i && mode <= 5) {
        assert(localized_index == iterations);
        if (!mode && budget >= tails[i][2] * 2) assert(localized_index > 1);
    }
}

int main(void) {
    for (unsigned i = 0; tails[i][0]; ++i)
        for (unsigned seed = 0; seed < 16; ++seed) {
            for (unsigned n = 0; n <= 2 * tails[i][2] + 1; ++n)
                run(i, seed, n, 0);
            for (unsigned m = 0; m <= (i ? 4u : 9u); ++m)
                run(i, seed, 127, m);
        }
}
