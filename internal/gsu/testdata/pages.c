#include "snesrecomp/gsu.h"
#include <assert.h>

static uint8_t reader(void *ctx, uint32_t offset) {
    (void)ctx;
    (void)offset;
    assert(0);
    return 0;
}

int main(void) {
    static uint8_t ram[32768];
    SrGsu g;
    assert(sr_gsu_init(&g, &g_sr_gsu_program, ram, sizeof ram, reader, ram));
    for (unsigned page = 31; page <= 37; ++page) {
        uint16_t pc = page << 10;
        sr_gsu_reset(&g);
        sr_gsu_write(&g, 0, 0x303a, SR_GSU_RON | SR_GSU_RAN);
        sr_gsu_write(&g, 0, 0x301e, (uint8_t)pc);
        sr_gsu_write(&g, 0, 0x301f, pc >> 8);
        unsigned n = sr_gsu_step(&g, 1);
        if (page == 31 || page == 34 || page == 37) {
            assert(n == 0 && g.fault == SR_GSU_MISSING_CODE && g.fault_pc == pc);
        } else {
            assert(n == 1 && !g.fault && (g.sfr & SR_GSU_IRQ));
        }
    }
}
