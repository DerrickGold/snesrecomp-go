#include "snesrecomp/gsu.h"
#include <assert.h>
#include <stddef.h>

static uint8_t ram[32768];
static unsigned offers;
static uint8_t read_byte(void *ctx, uint32_t offset) {
    (void)ctx; (void)offset; assert(0);
    return 0;
}
static unsigned decline(void *ctx, SrGsu *g, unsigned budget) {
    (void)ctx;
    assert(g->pc == 0x8c00 && budget && ++offers == 1);
    return 0;
}
static void start(SrGsu *g, unsigned pc) {
    assert(sr_gsu_init(g, &g_sr_gsu_program, ram, sizeof ram, read_byte, NULL));
    sr_gsu_set_region_hook(g, decline, NULL);
    offers = 0;
    g->pc = pc;
    g->r[15] = pc + 1;
    g->sfr = SR_GSU_GO;
    g->scmr = SR_GSU_RON | SR_GSU_RAN;
}
int main(void) {
    SrGsu g;
    for (unsigned first = 1; first <= 12; ++first) {
        start(&g, 0x8000);
        unsigned used = sr_gsu_step(&g, first);
        assert(used == (first < 9 ? first : 9));
        used += sr_gsu_step(&g, 12);
        assert(offers == 1 && used == 9 && !g.fault && (g.sfr & SR_GSU_IRQ));
        for (unsigned r = 1; r <= 6; ++r) assert(g.r[r] == 1);
    }
    start(&g, 0x8c00);
    assert(sr_gsu_step(&g, 15) == 6 && offers == 1 && !g.r[1] && g.r[6] == 1);
    start(&g, 0x8020);
    g.scmr = SR_GSU_RON;
    assert(sr_gsu_step(&g, 10) == 2 && g.pc == 0x8c20 && !g.fault);
    g.scmr |= SR_GSU_RAN;
    assert(sr_gsu_step(&g, 10) == 3 && g.r[7] == 1);
    static const unsigned missing[] = {0x7c00,0x8400,0x8800,0x8c10,0x9800};
    for (unsigned i=0;i<sizeof missing/sizeof *missing;++i) {
        start(&g,missing[i]);
        assert(!sr_gsu_step(&g, 1) && g.fault == SR_GSU_MISSING_CODE && g.fault_pc == missing[i]);
    }
}
