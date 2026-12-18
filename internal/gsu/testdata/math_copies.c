#define SNESRECOMP_GSU_PROFILE 1
#include "snesrecomp/gsu.h"
#include <assert.h>
#include <string.h>

static uint8_t ram[2][32768];
static unsigned issued, tails, streams, slices, scales;

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g; (void)pc;
    issued += count;
    tails += kind == SR_GSU_WORK_LOOP_TAIL;
    streams += kind == SR_GSU_WORK_ROM_STREAM;
    slices += kind == SR_GSU_WORK_REGION && count == 8;
    scales += kind == SR_GSU_WORK_SCALE;
}

static uint8_t read_byte(void *ctx, uint32_t address) {
    (void)ctx;
    return (uint8_t)(address * 73);
}

bool fixture_stream(const SrGsu *g, uint8_t *dst, unsigned n) {
    for (unsigned j = 0; j < n; ++j)
        dst[j] = read_byte(NULL, (g->r[14] & 0x7fff) + 1 + j);
    return true;
}

static void run(unsigned path, unsigned live, unsigned seed, unsigned budget) {
    unsigned pc = 0x8000 + path * 256 + live * 1024 + (path < 2 ? 2 : 0);
    SrGsu g, ref;
    memset(ram, seed, sizeof ram);
    assert(sr_gsu_init(&g, &g_sr_gsu_program, ram[0], sizeof ram[0], read_byte, NULL));
    g.scmr = SR_GSU_RON | SR_GSU_RAN;
    g.sfr = SR_GSU_GO | SR_GSU_C;
    g.pc = pc;
    g.r[15] = pc + 1;
    g.r[13] = pc;
    g.r[12] = 4;
    g.r[14] = 0x8123;
    g.romdr = 0xcd;
    for (unsigned j = 0; j < 12; ++j) g.r[j] = seed * 16379 + j * 1879;
    memcpy(&ref, &g, sizeof g);
    ref.ram = ram[1];
    unsigned n = 0;
    while (n < budget && sr_gsu_step(&ref, 1)) ++n;
    issued = tails = streams = slices = scales = 0;
    assert(sr_gsu_step(&g, budget) == n && issued == n);
    ref.ram = g.ram;
    assert(!memcmp(&g, &ref, sizeof g));
    assert(!memcmp(ram[0], ram[1], sizeof ram[0]));
    if (live && path < 2) assert(!scales);
    if (path == 2 && budget == 11) assert(scales == 2u - live);
    if (path == 2 && budget == 8) assert(slices == 1 && scales == !live);
    if (budget == 80 && path < 2) {
        assert(path ? streams == 4 : tails == 3);
        assert(scales == (live ? 0u : 4u));
    }
}

int main(void) {
    for (unsigned path = 0; path < 3; ++path)
        for (unsigned live = 0; live < 2; ++live)
            for (unsigned seed = 0; seed < 8; ++seed)
                for (unsigned budget = 0; budget <= 80; ++budget)
                    run(path, live, seed, budget);
}
