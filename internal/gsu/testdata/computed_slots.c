#define SNESRECOMP_GSU_PROFILE 1
#include "snesrecomp/gsu.h"
#include <assert.h>
#include <string.h>

static uint8_t ram[2][32768];
static unsigned entries, reads;
void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    if (pc == 0x8008 && kind == SR_GSU_WORK_REGION) {
        assert(count == 3);
        ++entries;
    }
}
static uint8_t read_byte(void *ctx, uint32_t address) {
    (void)ctx;
    ++reads;
    return (uint8_t)(address ^ 0xa5);
}
static void compare(SrGsu *g, SrGsu *ref, unsigned budget) {
    reads = 0;
    unsigned n = 0;
    while (n < budget && sr_gsu_step(ref, 1)) ++n;
    unsigned expected = reads;
    entries = reads = 0;
    assert(sr_gsu_step(g, budget) == n && reads == expected);
    ref->ram = g->ram;
    assert(!memcmp(g, ref, sizeof *g) && !memcmp(ram[0], ram[1], sizeof ram[0]));
    ref->ram = ram[1];
}
int main(void) {
    for (unsigned cut = 0; cut <= 20; ++cut) {
        SrGsu g, ref;
        memset(ram, 0, sizeof ram);
        assert(sr_gsu_init(&g, &g_sr_gsu_program, ram[0], sizeof ram[0], read_byte, NULL));
        g.pc = 0x8000;
        g.r[15] = 0x8001;
        g.r[2] = 0x123;
        g.r[14] = 0xfffe;
        g.romdr = 0x20;
        g.sfr = SR_GSU_GO | SR_GSU_C;
        g.scmr = SR_GSU_RON | SR_GSU_RAN;
        memcpy(&ref, &g, sizeof ref);
        ref.ram = ram[1];
        compare(&g, &ref, cut);
        if (cut == 8) assert(g.pc == 0x8008 && g.jump && !entries);
        if (cut == 14) assert(g.pc == 0x8008 && !g.jump && !entries);
        if (cut >= 17) assert(entries == 1);
        compare(&g, &ref, 20);
        assert(!g.fault && !g.r[14] && g.r[7] == 1 && g.r[8] == 1);
    }
}
