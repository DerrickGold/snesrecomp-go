#define SNESRECOMP_GSU_PROFILE 1
#include "snesrecomp/gsu.h"
#include <assert.h>
#include <stdio.h>
#include <string.h>

extern const unsigned starts[];
static uint8_t ram[2][32768];
static unsigned scalar, entry, forwards;

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    if (kind == SR_GSU_WORK_SCALAR) scalar += count;
    if (kind == SR_GSU_WORK_LOCAL && pc == entry) ++forwards;
}

typedef struct {
    SrGsu g;
    unsigned reads, address;
    uint16_t r[15], flags, latch;
} Device;

static uint8_t observe(void *ctx, uint32_t address) {
    Device *d = ctx;
    ++d->reads;
    d->address = address;
    memcpy(d->r, d->g.r, sizeof d->r);
    d->flags = d->g.sfr;
    d->latch = d->g.ramaddr;
    return (uint8_t)address;
}

static void run(unsigned pc, unsigned seed, unsigned first, unsigned grant) {
    static const uint16_t x[] = {0, 1, 0x7fff, 0x8000, 0xffff, 0xffff, 0x8000, 0};
    static const uint16_t y[] = {0, 1, 1,      1,      1,      2,      0x8000, 0xffff};
    Device a = {0}, b;
    SrGsu *g = &a.g;
    memset(ram, 0x5a + seed, sizeof ram);
    assert(sr_gsu_init(g, &g_sr_gsu_program, ram[0], sizeof ram[0], observe, &a));
    g->pc = entry = pc;
    g->r[15] = pc + 1;
    g->scmr = grant;
    g->sfr = SR_GSU_GO | ((seed * 6 + 14) & 30);
    for (unsigned i = 0; i < 15; ++i)
        g->r[i] = 0x7fff + seed * 0x4e17 + i * 0x5fa1;
    g->r[0] = x[seed];
    g->r[1] = y[seed];
    g->r[4] = 0xfffd;
    g->r[6] = 3;
    memcpy(&b, &a, sizeof b);
    for (unsigned pass = 0; pass < 2; ++pass) {
        unsigned budget = pass ? 32 : first;
        forwards = 0;
        unsigned used = sr_gsu_step(g, budget);
        // These producer regions have just one definition, so a local
        // event here cannot come from the existing intra-region pass.
        if (!pass && grant == (SR_GSU_RON | SR_GSU_RAN)) {
            if (pc == starts[0]) assert(forwards == (first >= 5));
            if (pc >= starts[3] && pc <= starts[14]) assert(forwards == (first >= 6));
        }
        b.g.ram = ram[1];
        b.g.context = &b;
        unsigned n = 0;
        scalar = 0;
        while (n < budget && sr_gsu_step(&b.g, 1)) ++n;
        b.g.ram = ram[0];
        b.g.context = &a;
        if (used != n || n != scalar || memcmp(&a, &b, sizeof a) ||
            memcmp(ram[0], ram[1], sizeof ram[0])) {
            fprintf(stderr, "entry %04x seed %u first %u grants %x pass %u used %u/%u scalar %u "
                "PC %04x/%04x flags %04x/%04x R0 %04x/%04x\n",
                pc, seed, first, grant, pass, used, n, scalar, g->pc, b.g.pc,
                g->sfr, b.g.sfr, g->r[0], b.g.r[0]);
            assert(0);
        }
        g->scmr = b.g.scmr = SR_GSU_RON | SR_GSU_RAN;
    }
    assert(!g->fault && (g->sfr & SR_GSU_IRQ));
}

int main(void) {
    for (unsigned i = 0; starts[i]; ++i) {
        for (unsigned seed = 0; seed < 8; ++seed) {
            for (unsigned first = 0; first <= 20; ++first)
                run(starts[i], seed, first, SR_GSU_RON | SR_GSU_RAN);
            run(starts[i], seed, 32, SR_GSU_RON);
            run(starts[i], seed, 32, SR_GSU_RAN);
        }
    }
}
