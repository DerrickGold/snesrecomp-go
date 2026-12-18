#include "snesrecomp/gsu.h"
#include <assert.h>
#include <string.h>

static unsigned pages, dispatches, filled, calls;
static uint8_t ram[32768];

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    (void)pc;
    if (kind == SR_GSU_WORK_PAGE) ++pages;
    if (kind == SR_GSU_WORK_DISPATCH) ++dispatches;
    if (kind == SR_GSU_WORK_FILL) filled += count;
}

static uint8_t read_byte(void *ctx, uint32_t addr) {
    (void)ctx;
    (void)addr;
    assert(0);
    return 0;
}

static unsigned decline(void *ctx, SrGsu *g, unsigned left) {
    (void)ctx;
    assert(g->pc == 0x8031 + calls && left == 3 - calls);
    ++calls;
    return 0;
}

static void start(SrGsu *g, uint16_t pc) {
    pages = dispatches = filled = calls = 0;
    memset(ram, 0xcc, sizeof ram);
    assert(sr_gsu_init(g, &g_sr_gsu_program, ram, sizeof ram, read_byte, NULL));
    g->pc = pc;
    g->r[15] = pc + 1;
    g->sfr = SR_GSU_GO | SR_GSU_V;
    g->scmr = SR_GSU_RON | SR_GSU_RAN;
}

int main(void) {
    SrGsu g;
    start(&g, 0x8020);
    g.scmr = SR_GSU_RON;
    assert(sr_gsu_step(&g, 8) == 2 && g.r[1] == 0xff80 && g.pc == 0x8024);
    assert(pages == 1 && dispatches == 3 && !g.fault);
    assert(sr_gsu_step(&g, 8) == 0 && g.pc == 0x8024 && pages == 2);
    g.scmr |= SR_GSU_RAN;
    assert(sr_gsu_step(&g, 8) == 2 && g.r[0] == 0xcccc && !(g.sfr & SR_GSU_GO));
    start(&g, 0x8030);
    sr_gsu_set_region_hook(&g, decline, NULL);
    assert(sr_gsu_step(&g, 4) == 4 && calls == 2 && pages == 1 && !g.fault);

    for (unsigned k = 0; k < 2; ++k) {
        uint16_t head = k ? 0xffff : 0x83ff;
        // Exercise every cut, including LOOP's taken and untaken delay slot.
        for (unsigned cut = 1; cut <= 3; ++cut) {
            for (unsigned last = 0; last <= 1; ++last) {
                start(&g, head);
                g.r[0] = 0xfca1;
                g.r[1] = 0xfffd;
                g.r[12] = last ? 2 : 12;
                g.r[13] = head;
                assert(sr_gsu_step(&g, 4 + cut) == 4 + cut);
                assert(filled == 4 + cut && dispatches == 1);
                assert(g.pc == (uint16_t)(head + cut));
                assert(g.r[1] == (cut == 1 ? 0xffff : 0) && g.ramaddr == 0xffff);
                assert(g.r[12] == (last ? 1 : 11) - (cut == 3));
                assert(g.jump == (cut == 3 && !last));
                assert(g.r[15] == (g.jump ? head : (uint16_t)(head + cut + 1)));
                assert(!!(g.sfr & SR_GSU_Z) == (cut == 2 || (cut == 3 && last)));
                assert(!!(g.sfr & SR_GSU_S) == (cut == 1));
                g.r[0] = 0xa5a5;
                dispatches = filled = 0;
                unsigned n = 4 - cut + (last ? 1 : 16);
                assert(sr_gsu_step(&g, n) == n && !g.fault);
                assert(ram[32766] == 0xfc && ram[32767] == 0xa1);
                if (!last) {
                    assert(filled == n && dispatches == 1);
                    assert(g.pc == head && !g.jump && g.r[1] == 9 && g.r[12] == 6);
                    for (unsigned j = 0; j < 8; ++j) assert(ram[j] == 0xa5);
                } else {
                    assert(!g.r[12] && !(g.sfr & SR_GSU_GO) && g.r[1] == 1 && ram[0] == 0xcc);
                }
            }
        }
        start(&g, head);
        g.r[0] = 0x1234;
        g.r[1] = 0xfffd;
        g.r[12] = 10;
        g.r[13] = head;
        assert(sr_gsu_step(&g, 1) == 1 && g.pc == (uint16_t)(head + 1));
        assert(g.r[1] == 0xfffd && g.ramaddr == 0xfffd);
        // No speculative repetition of the first store. Change the data
        // and read through both 16-bit wrap and a 32 KiB RAM mirror.
        g.r[0] = 0x5a5a;
        pages = dispatches = 0;
        assert(sr_gsu_step(&g, 32) == 32 && pages == 1 && dispatches == 1);
        assert(g.pc == (uint16_t)(head + 1) && filled == 32 && !g.fault);
        assert(g.r[1] == 13 && g.ramaddr == 13 && g.r[12] == 2);
        assert(ram[32764] == 0x12 && ram[32765] == 0x34);
        for (unsigned j = 0; j < 16; ++j) assert(ram[(32766+j)&32767] == 0x5a);
        assert(ram[14] == 0xcc);
        assert(sr_gsu_step(&g, 8) == 8 && !g.r[12] && g.r[1] == 17);
        assert(!(g.sfr & SR_GSU_GO) && !g.fault);
    }
}
