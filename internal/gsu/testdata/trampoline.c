#include "snesrecomp/gsu.h"
#include <assert.h>
#include <string.h>

static uint8_t ram[2][32768];
static unsigned dispatches, jumps;
void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    if (kind == SR_GSU_WORK_DISPATCH) ++dispatches;
    if (kind == SR_GSU_WORK_REGION && (uint16_t)pc <= 255 && count == 2) ++jumps;
}

typedef struct {
    SrGsu g;
    unsigned reads, offers;
    uint32_t address, hook_pc;
} Device;

static uint8_t read_byte(void *context, uint32_t offset) {
    Device *d = context;
    ++d->reads;
    d->address = offset;
    return 0x29;
}

static unsigned offer(void *context, SrGsu *g, unsigned budget) {
    Device *d = context;
    assert(budget);
    ++d->offers;
    d->hook_pc = g->pc;
    return 0;
}

static void compare(Device *a, Device *b, unsigned budget) {
    unsigned used = 0;
    while (used < budget && sr_gsu_step(&b->g, 1)) ++used;
    dispatches = jumps = 0;
    assert(sr_gsu_step(&a->g, budget) == used);
    b->g.ram = a->g.ram;
    b->g.context = b->g.region_context = a;
    assert(!memcmp(a, b, sizeof *a));
    b->g.ram = ram[1];
    b->g.context = b->g.region_context = b;
    assert(!memcmp(ram[0], ram[1], sizeof ram[0]));
}

enum { CLEAN, ALT, NO_RAM, BAD_BANK, PENDING };
static void run(uint32_t pc, uint8_t index, unsigned budget, unsigned mode) {
    Device a = {0}, b;
    SrGsu *g = &a.g;
    memset(ram, 0x5a, sizeof ram);
    assert(sr_gsu_init(g, &g_sr_gsu_program, ram[0], sizeof ram[0], read_byte, &a));
    sr_gsu_set_region_hook(g, offer, &a);
    g->pc = pc;
    g->pbr = pc >> 16;
    g->r[15] = pc + 1;
    g->r[14] = 0x7fff;
    g->r[0] = 0x21;
    g->sfr = SR_GSU_GO | SR_GSU_V | SR_GSU_C | (mode == ALT ? SR_GSU_ALT1 : 0);
    g->scmr = SR_GSU_RON | (mode == NO_RAM ? 0 : SR_GSU_RAN);
    g->jump = mode == PENDING;
    g->rombr = mode == BAD_BANK ? 0x60 : 0x43;
    g->rambr = 1;
    g->romdr = index;
    memcpy(&b, &a, sizeof b);
    b.g.ram = ram[1];
    b.g.context = b.g.region_context = &b;
    compare(&a, &b, budget);
    const unsigned total = pc == 0x183a0 ? 13 : 5;
    if (mode == CLEAN && budget == total && (pc == 0x8300 || pc == 0x18300 ||
            pc == 0x18380 || pc == 0x183a0)) {
        unsigned first = pc == 0x8300 ? 0 : 0x21;
        unsigned n = pc == 0x8300 ? 2 : 3;
        unsigned delta = index - first;
        if (delta < 4*n && !(delta & 3)) {
            assert(!g->fault && jumps == 1 && dispatches == 1);
            assert(g->pc == (pc == 0x8300 ? 0x8520 : 0x18620) + (delta/4)*32);
            assert(g->r[15] == (uint16_t)(g->pc + 1));
            if (pc == 0x18380) assert(g->r[0] == 0x21 + index);
            else assert(a.reads == 1 && g->romdr == 0x29);
        }
    }
    if (pc == 0x18300 && mode == CLEAN && budget == 6) {
        if (index == 0x2d) assert(a.offers == 1 && a.hook_pc == 0x1002d);
        if (index == 0x29) assert(a.offers == 1 && a.hook_pc == 0x18660);
        if (index == 0x35) assert(g->r[4] == 1);
    }
    compare(&a, &b, 8);
}

int main(void) {
    const uint32_t roots[] = {0x8300, 0x18300, 0x18320, 0x18340, 0x18360, 0x18380, 0x183a0, 0x183c0};
    for (unsigned i = 0; i < sizeof roots / sizeof roots[0]; ++i)
        for (unsigned n = 0; n < 256; ++n)
            for (unsigned budget = 0; budget <= (roots[i] == 0x183a0 ? 15u : 7u); ++budget)
                run(roots[i], n, budget, CLEAN);
    for (unsigned mode = ALT; mode <= PENDING; ++mode)
        for (unsigned budget = 0; budget <= 7; ++budget)
            run(0x18300, 0x21, budget, mode);
}
