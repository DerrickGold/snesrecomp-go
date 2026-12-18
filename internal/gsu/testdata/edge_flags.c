#include "snesrecomp/gsu.h"
#include <assert.h>
#include <stdio.h>
#include <string.h>

extern const unsigned test_roots;
static uint8_t ram[32768];

typedef struct {
    SrGsu g;
    unsigned reads, seen;
} Device;

static uint8_t read_rom(void *ctx, uint32_t addr) {
    Device *d = ctx;
    ++d->reads;
    d->seen = d->g.sfr & (SR_GSU_S | SR_GSU_Z | SR_GSU_C | SR_GSU_V);
    return (uint8_t)addr;
}

static void start(Device *d, uint16_t pc, unsigned x, unsigned y, unsigned flags, unsigned grants) {
    *d = (Device){0};
    SrGsu *g = &d->g;
    assert(sr_gsu_init(g, &g_sr_gsu_program, ram, sizeof ram, read_rom, d));
    g->pc = pc;
    g->r[15] = pc + 1;
    g->r[0] = x;
    g->r[1] = y;
    g->r[2] = 13;
    g->r[3] = 0x7fff;
    g->r[6] = 1;
    g->sfr = SR_GSU_GO | flags;
    g->scmr = grants;
}

int main(void) {
    const unsigned values[] = {0, 1, 127, 128, 255, 0x7fff, 0x8000, 0x8080, 0xffff};
    const unsigned grants = SR_GSU_RAN | SR_GSU_RON;
    for (unsigned root = 0; root < test_roots; ++root)
    for (unsigned i = 0; i < sizeof values / sizeof values[0]; ++i)
    for (unsigned j = 0; j < sizeof values / sizeof values[0]; ++j)
    for (unsigned first = 1; first <= 14; ++first) {
        Device a, b;
        unsigned pc = 0x8000 + 16*root;
        unsigned flags = ((i+3*j) & 15) << 1;
        unsigned grant = first == 13 ? SR_GSU_RON : first == 14 ? SR_GSU_RAN : grants;
        start(&a, pc, values[i], values[j], flags, grant);
        start(&b, pc, values[i], values[j], flags, grant);
        for (unsigned pass = 0; pass < 2; ++pass) {
            unsigned budget = pass ? 16 : first;
            unsigned used = sr_gsu_step(&a.g, budget);
            unsigned expected = 0;
            while (expected < budget && sr_gsu_step(&b.g, 1)) ++expected;
            if (used != expected || a.g.pc != b.g.pc || a.g.sfr != b.g.sfr ||
                a.g.fault != b.g.fault || a.g.jump != b.g.jump || a.g.src != b.g.src ||
                a.g.dst != b.g.dst || a.g.instructions != b.g.instructions ||
                a.g.romdr != b.g.romdr || a.reads != b.reads || a.seen != b.seen ||
                memcmp(a.g.r, b.g.r, sizeof a.g.r)) {
                fprintf(stderr, "%04x input %04x %04x budget %u pass %u flags %04x/%04x pc %04x/%04x\n",
                    pc, values[i], values[j], first, pass, a.g.sfr, b.g.sfr, a.g.pc, b.g.pc);
                return 1;
            }
            a.g.scmr = b.g.scmr = grants;
        }
    }
}
