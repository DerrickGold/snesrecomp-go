#define SNESRECOMP_GSU_PROFILE 1
#include "snesrecomp/gsu.h"
#include <assert.h>
#include <stdio.h>
#include <string.h>

extern const unsigned starts[];
static uint8_t ram[2][32768];
static unsigned regions, issued;
enum { grants = SR_GSU_RAN | SR_GSU_RON, flags = SR_GSU_S | SR_GSU_V | SR_GSU_C | SR_GSU_Z };

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    (void)pc;
    issued += count;
    if (kind == SR_GSU_WORK_REGION) ++regions;
}

typedef struct {
    SrGsu g;
    unsigned reads;
    uint16_t seen[4][16];
} Device;

static uint8_t observe(void *context, uint32_t address) {
    Device *d = context;
    assert(d->reads < 4);
    uint16_t *seen = d->seen[d->reads++];
    memcpy(seen, d->g.r, 15 * sizeof(*seen));
    seen[15] = d->g.sfr & flags;
    return (uint8_t)address;
}

/* Check all possible output values independently of the scalar helper. */
static void exhaustive(void) {
    Device d = {0};
    SrGsu *g = &d.g;
    assert(sr_gsu_init(g, &g_sr_gsu_program, ram[0], sizeof ram[0], observe, &d));
    g->scmr = grants;
    for (unsigned x = 0; x < 65536; ++x) {
        g->pc = starts[0];
        g->r[15] = g->pc + 1;
        g->r[7] = (x & 0xff00u) | 0x5au;
        g->r[8] = (x << 8) | 0xa5u;
        g->sfr = SR_GSU_GO | ((x * 13u) & flags);
        unsigned f = SR_GSU_GO;
        const unsigned bits = x | (x >> 8);
        if (bits & 128) f |= SR_GSU_S;
        if (bits & 192) f |= SR_GSU_V;
        if (bits & 224) f |= SR_GSU_C;
        if (bits & 240) f |= SR_GSU_Z;
        assert(sr_gsu_step(g, 2) == 2);
        assert(g->r[0] == x && g->sfr == f && g->pc == starts[0] + 2);
    }
    assert(regions == 65536 && issued == 2 * regions);
}

static void compare(unsigned pc, unsigned seed, unsigned first, unsigned grant) {
    Device a = {0}, b;
    SrGsu *g = &a.g;
    memset(ram, seed, sizeof ram);
    assert(sr_gsu_init(g, &g_sr_gsu_program, ram[0], sizeof ram[0], observe, &a));
    g->pc = pc;
    g->r[15] = pc + 1;
    g->sfr = SR_GSU_GO | (seed << 1);
    g->scmr = grant;
    for (unsigned i = 0; i < 15; ++i)
        g->r[i] = seed * 0x1733 + i * 0x28ef;
    g->r[12] = 3;
    if (pc == starts[1]) {
        g->r[7] = 0x84ff;
        g->r[8] = 0x00cc;
    }
    memcpy(&b, &a, sizeof a);
    for (unsigned pass = 0; pass < 2; ++pass) {
        const unsigned budget = pass ? 128 : first;
        issued = 0;
        unsigned used = sr_gsu_step(g, budget);
        assert(issued == used);
        b.g.context = &b;
        b.g.ram = ram[1];
        unsigned scalar = 0;
        while (scalar < budget && sr_gsu_step(&b.g, 1)) ++scalar;
        b.g.context = &a;
        b.g.ram = ram[0];
        if (used != scalar || memcmp(&a, &b, sizeof a) || memcmp(ram[0], ram[1], sizeof ram[0])) {
            fprintf(stderr, "MERGE PC %04x seed %u budget %u grants %x pass %u flags %04x/%04x PC %04x/%04x\n",
                    pc, seed, first, grant, pass, g->sfr, b.g.sfr, g->pc, b.g.pc);
            assert(0);
        }
        g->scmr = b.g.scmr = grants;
    }
    assert(!g->fault && (g->sfr & SR_GSU_IRQ));
}

int main(void) {
    exhaustive();
    for (unsigned i = 0; starts[i]; ++i)
        for (unsigned seed = 0; seed < 16; ++seed) {
            for (unsigned first = 0; first <= 32; ++first)
                compare(starts[i], seed, first, grants);
            compare(starts[i], seed, 32, SR_GSU_RAN);
            compare(starts[i], seed, 32, SR_GSU_RON);
        }
}
