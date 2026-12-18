#include "snesrecomp/gsu.h"
#include <assert.h>
#include <string.h>

static uint8_t ram[32768];
static SrGsu g;
static unsigned reads;

static uint8_t reader(void *context, uint32_t offset) {
    assert(context == ram);
    ++reads;
    if (offset == 0x18) return 0xfe;
    assert(offset == 0x1000 || offset == 0x1001);
    return offset == 0x1000 ? 0x90 : 0x91;
}

static void launch(uint16_t pc) {
    sr_gsu_reset(&g);
    sr_gsu_write(&g, 0, 0x303a, SR_GSU_RON | SR_GSU_RAN);
    sr_gsu_write(&g, 0, 0x301e, (uint8_t)pc);
    sr_gsu_write(&g, 0, 0x301f, pc >> 8);
    reads = 0;
}
static void run(unsigned slice) {
    while (g.sfr & SR_GSU_GO) {
        unsigned n = sr_gsu_step(&g, slice);
        assert(n && n <= slice && !g.fault && g.instructions < 256);
    }
    assert(g.sfr & SR_GSU_IRQ);
}

int main(void) {
    assert(sr_gsu_init(&g, &g_sr_gsu_program, ram, sizeof ram, reader, ram));
    const int factors[] = {-32768, -32767, -193, -1, 0, 1, 123, 32767};
    for (unsigned a = 0; a < 8; a++) for (unsigned b = 0; b < 8; b++) {
        uint32_t prod = (uint32_t)(factors[a] * factors[b]);
        for (unsigned slice = 1; slice <= 4; slice++) {
            launch(0x8000);
            g.r[0] = factors[a];
            g.r[6] = factors[b];
            g.sfr |= SR_GSU_V;
            run(slice);
            assert(!reads && g.instructions == 4 && g.r[15] == 0x8005);
            assert(g.r[0] == prod >> 16 && g.r[5] == (uint16_t)(prod >> 15));
            assert(!!(g.sfr & SR_GSU_C) == (prod >> 31));
            assert(!!(g.sfr & SR_GSU_S) == (g.r[5] >> 15));
            assert(!!(g.sfr & SR_GSU_Z) == !g.r[5] && (g.sfr & SR_GSU_V));
        }
    }
    launch(0x8001);
    g.r[0] = 3;
    run(4);
    assert(g.r[5] == 6 && g.instructions == 3);
    launch(0x8010);
    run(4);
    assert(reads == 1 && g.r[1] == 0xffff);
    launch(0x8020);
    g.scmr = 0;
    assert(!sr_gsu_step(&g, 100) && g.pc == 0x8020);
    g.scmr = SR_GSU_RON;
    assert(sr_gsu_step(&g, 100) == 2 && g.pc == 0x8026);
    assert(!sr_gsu_step(&g, 100));
    g.scmr |= SR_GSU_RAN;
    run(1);
    assert(g.r[3] == 0x1234 && ram[2] == 0x12 && ram[3] == 0x34);
    launch(0x8030);
    run(10);
    assert(reads == 2 && g.r[4] == 0x90 && g.r[5] == 0x91);
    launch(0x8040);
    g.r[8] = 0x8877;
    assert(sr_gsu_step(&g, 3) == 2 && g.fault == SR_GSU_MISSING_CODE);
    assert(g.fault_pc == 0x8877 && !reads && !sr_gsu_step(&g, 10));
    launch(0x8050);
    run(2);
    assert(g.r[5] == 3 && g.r[6] == 3 && !g.r[12]);
    launch(0x8060);
    g.r[0] = 0x8000;
    g.r[1] = 1;
    run(4);
    assert(g.r[0] == 0x8000 && (g.sfr & 30) == (SR_GSU_V | SR_GSU_C));
    launch(0x8070);
    g.r[0] = g.r[6] = 3;
    run(10);
    assert(g.r[4] == 9 && g.r[0] == 0);
    launch(0x8080);
    g.r[0] = 0x4000;
    g.r[6] = 2;
    run(10);
    assert(g.r[0] == 1 && g.instructions == 3);
    launch(0x8090);
    g.r[0] = 0x100;
    g.r[8] = 1;
    run(10);
    assert(g.pbr == 1 && g.r[3] == 1 && g.r[4] == 1 && g.cbr == 0x100);
    launch(0x80a0);
    run(1);
    assert(g.r[11] == 0x80a5 && g.r[0] == 1 && g.r[1] == 1);
    launch(0x8000);
    sr_gsu_write(&g, 0, 0x3100, 0);
    assert(g.fault == SR_GSU_CACHE_WRITE && !sr_gsu_step(&g, 10));
}
