/* The ordinary reference issues one instruction at a time. The counters
 * require an actual direct traversal, in addition to matching its effects. */
#include "snesrecomp/gsu.h"
#include <assert.h>
#include <string.h>

static uint8_t ram[2][32768];
static unsigned retired[SR_GSU_WORK_KINDS], dispatches;
enum { SELF, NONSELF, SKIP, NO_RAM, PREFIX, INVALID_ROM };
enum { START = 0x8000, HEAD = 0x8004, AFTER = 0x8006 };

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    if (kind == SR_GSU_WORK_PLOT) assert(pc == HEAD && !(count & 1));
    retired[kind] += count;
    if (kind == SR_GSU_WORK_DISPATCH) ++dispatches;
}

static uint8_t no_read(void *context, uint32_t offset) {
    (void)context;
    (void)offset;
    assert(0);
    return 0;
}

static void compare(SrGsu *g, SrGsu *ref, unsigned budget) {
    unsigned used = 0;
    while (used < budget && sr_gsu_step(ref, 1)) ++used;
    memset(retired, 0, sizeof retired);
    dispatches = 0;
    assert(sr_gsu_step(g, budget) == used);
    assert(used == retired[SR_GSU_WORK_REGION] + retired[SR_GSU_WORK_PLOT] +
                   retired[SR_GSU_WORK_SCALAR]);
    assert(!g->fault && !ref->fault);
    ref->ram = g->ram;
    assert(!memcmp(g, ref, sizeof *g));
    ref->ram = ram[1];
    assert(!memcmp(ram[0], ram[1], sizeof ram[0]));
}

static void run(unsigned mode, unsigned count, unsigned budget) {
    SrGsu g, ref;
    memset(ram, 0xa5, sizeof ram);
    assert(sr_gsu_init(&g, &g_sr_gsu_program, ram[0], sizeof ram[0], no_read, NULL));
    g.scmr = SR_GSU_RON | 0x21 | (mode == NO_RAM ? 0 : SR_GSU_RAN);
    g.sfr = SR_GSU_GO | SR_GSU_V | SR_GSU_C;
    g.pc = START;
    g.r[0] = 0x7ffe;
    g.r[1] = 0xfffa;
    g.r[2] = 103;
    g.r[4] = mode == SKIP ? 0 : 0xffff;
    g.r[5] = 0x7fff;
    g.r[12] = count;
    g.r[13] = mode == NONSELF ? 0x8040 : HEAD;
    g.colr = 0xcd;
    g.por = 2;
    g.pixels[0].pending = 0x21;
    g.pixels[0].block = 103*32 + 31;
    g.pixels[1].pending = 0x0f;
    g.pixels[1].block = 103*32 + 30;
    if (mode == PREFIX || mode == INVALID_ROM) {
        g.pc = HEAD;
        g.sfr |= SR_GSU_ALT1 | SR_GSU_WITH;
        g.dst = 4;
        g.src = 8;
        if (mode == INVALID_ROM) g.rombr = 0x60;
    }
    g.r[15] = g.pc + 1;
    memcpy(&ref, &g, sizeof ref);
    ref.ram = ram[1];
    compare(&g, &ref, budget);
    const unsigned span = 2u * (count ? count : 65536u);
    if (mode == SELF) {
        if (budget == 3 + span || budget == 6 + span) {
            assert(dispatches == 1 && retired[SR_GSU_WORK_PLOT] == span);
            assert(retired[SR_GSU_WORK_REGION] == budget - span);
            assert(g.pc == AFTER + budget - span - 3);
        }
        if (budget == 2 + span) {
            /* One instruction short of the last PLOT. */
            assert(g.pc == HEAD + 1 && g.r[15] == AFTER && !g.r[12]);
            assert(retired[SR_GSU_WORK_PLOT] == span - 2);
        }
        if (budget == 4 + span || budget == 5 + span) {
            assert(retired[SR_GSU_WORK_REGION] == 3);
            assert(retired[SR_GSU_WORK_SCALAR] == budget - 3 - span);
        }
    } else if (mode == INVALID_ROM) {
        assert(!retired[SR_GSU_WORK_REGION]);
    } else if (mode == NONSELF || mode == SKIP || mode == NO_RAM) {
        assert(!retired[SR_GSU_WORK_PLOT]);
    }
    /* Cover resumption and the originally refused grant. */
    g.scmr |= SR_GSU_RAN;
    ref.scmr |= SR_GSU_RAN;
    compare(&g, &ref, 11);
}

int main(void) {
    const unsigned counts[] = {0, 1, 2, 7, 8, 17, 33, 32769, 65535};
    for (unsigned i = 0; i < sizeof counts / sizeof counts[0]; ++i)
        for (unsigned budget = 0; budget <= 73; ++budget)
            for (unsigned mode = SELF; mode <= INVALID_ROM; ++mode)
                run(mode, counts[i], budget);
    /* A zero counter represents a full 65536 iterations. */
    for (unsigned budget = 131074; budget <= 131079; ++budget)
        run(SELF, 0, budget);
}
