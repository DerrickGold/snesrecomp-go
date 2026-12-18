#include "snesrecomp/gsu.h"
#include <assert.h>
#include <string.h>

extern const uint32_t branch_entries[];
static uint8_t ram[2][32768];
static unsigned dispatches, native;

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    (void)pc;
    if (kind == SR_GSU_WORK_DISPATCH) ++dispatches;
    if (kind == SR_GSU_WORK_REGION) native += count;
}

typedef struct {
    SrGsu g;
    unsigned reads, observed;
} Device;

static uint8_t observe(void *context, uint32_t offset) {
    Device *d = context;
    ++d->reads;
    d->observed = (d->g.r[14] << 8) | (d->g.sfr & 30);
    return (uint8_t)offset;
}

static void compare(Device *a, Device *b, unsigned budget) {
    unsigned n = 0;
    while (n < budget && sr_gsu_step(&b->g, 1)) ++n;
    dispatches = native = 0;
    assert(sr_gsu_step(&a->g, budget) == n);
    assert(!a->g.fault && !b->g.fault);
    b->g.ram = a->g.ram;
    b->g.context = a;
    assert(!memcmp(a, b, sizeof *a));
    b->g.ram = ram[1];
    b->g.context = b;
    assert(!memcmp(ram[0], ram[1], sizeof ram[0]));
}

static void run(unsigned index, unsigned flags, unsigned budget) {
    Device a = {0}, b;
    memset(ram, 0x5a, sizeof ram);
    SrGsu *g = &a.g;
    assert(sr_gsu_init(g, &g_sr_gsu_program, ram[0], sizeof ram[0], observe, &a));
    g->pc = branch_entries[index];
    g->pbr = g->pc >> 16;
    g->r[15] = g->pc + 1;
    g->sfr = SR_GSU_GO | flags;
    g->scmr = SR_GSU_RON | SR_GSU_RAN;
    g->colr = 3;
    g->r[0] = 0x7ff7;
    g->r[1] = g->r[2] = 0xffff;
    g->r[8] = g->r[13] = 0x8600;
    g->r[12] = 2;
    memcpy(&b, &a, sizeof b);
    b.g.ram = ram[1];
    b.g.context = &b;
    compare(&a, &b, budget);
    if (index < 11) {
        /* The first eleven entries are BRA through BVS, each followed
         * by ADD R15, two native instructions on each arm, then STOP. */
        const bool s = flags & SR_GSU_S, z = flags & SR_GSU_Z;
        const bool c = flags & SR_GSU_C, v = flags & SR_GSU_V;
        const bool branch[] = {true, s == v, s != v, !z, z, !s, s, !c, c, !v, v};
        uint16_t selected = branch_entries[index] + (branch[index] ? 7 : 3);
        if (budget == 2) {
            assert(g->pc == selected && g->r[15] == selected + 1);
            assert(g->r[0] == (uint16_t)(0x7ff7 + selected));
        }
        if (budget == 4) assert(dispatches == 1 && native == 4);
    }
    compare(&a, &b, 10);
}

int main(void) {
    for (unsigned i = 0; branch_entries[i]; ++i)
        for (unsigned flags = 0; flags < 32; flags += 2)
            for (unsigned budget = 0; budget <= 8; ++budget)
                run(i, flags, budget);
}
