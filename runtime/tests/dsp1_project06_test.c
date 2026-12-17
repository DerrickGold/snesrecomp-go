/* Direct $06 protocol, using a synthetic three-word response. No program
 * image is required. Compare all chip fields with the single-read path. */
#include "snesrecomp/dsp1_program.h"
#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/runner.h"
#include "snes/cart.h"
#include "snes/cart_map.h"
#include "snes/dsp1.h"
#include "snes/snes.h"

#include <stdio.h>
#include <string.h>

extern SrEventMask g_sr_runner_event_mask;
extern uint32_t g_sr_dsp1_projection_stats[5];
static Snes snes;
static Cart cart;
Snes *g_snes = &snes;
static CpuState cpu;
static SrUpd77c25State *live;
static int failures;
static unsigned bus_reads;

#define CHECK(test) do { if (!(test)) { \
    fprintf(stderr, "DSP-1 projection line %d: %s\n", __LINE__, #test); ++failures; \
} } while (0)

/* A decline must not even issue the first ordinary bus access. */
uint8_t cpu_read8(CpuState *state, uint8_t bank, uint16_t address) {
    (void)state;
    ++bus_reads;
    return cart_read(&cart, bank, address);
}
uint16_t cpu_read16(CpuState *state, uint8_t bank, uint16_t address) {
    uint16_t low = cpu_read8(state, bank, address);
    return low | (uint16_t)cpu_read8(state, bank, (uint16_t)(address + 1)) << 8;
}

static void synthetic(SrUpd77c25State *s) {
    live = s;
    if (s->pc == 0x3ac) {
        /* Capture input before filling the output bank, including DP wrap. */
        const uint16_t x = s->ram[0xbc], y = s->ram[0xac];
        s->dp = (uint8_t)x;
        s->sr = (uint16_t)(SR_UPD77C25_SR_RQM | (y & 0x6bffu));
        s->pc = 0x414;
        for (unsigned i = 0; i < 256; ++i)
            s->ram[i] = (uint16_t)(x + i * 257u + y);
        s->cycles += 77;
        return;
    }
    s->pc = 4;
    s->sr = 0x8400;
    s->dr = 0x80;
    s->acc_b = 0xc0;
}

/* The test double models only the output boundary of the verified image. */
static const SrDsp1Program program = {
    sizeof(SrDsp1Program), synthetic,
    "91e87d11e1c30d172556bed2211cce2efa94ba595f58c5d264809ef4d363a97b"
};

static void decline(void) {
    uint16_t out[4] = {1, 2, 3, 4};
    SrUpd77c25State before;
    uint32_t counters[5];
    memcpy(&before, live, sizeof before);
    memcpy(counters, g_sr_dsp1_projection_stats, sizeof counters);
    CHECK(!sr_dsp1_project06_results(&cpu, out));
    CHECK(out[0] == 1 && out[1] == 2 && out[2] == 3 && out[3] == 4);
    CHECK(!memcmp(&before, live, sizeof before));
    CHECK(!memcmp(counters, g_sr_dsp1_projection_stats, sizeof counters));
    CHECK(!bus_reads);
}

static void compare(unsigned i) {
    cpu.DB = (uint8_t)((i & 31) | ((i & 32) << 2));
    g_sr_runner_event_mask = i & 64 ? SR_EVENT_MASK_ERROR : 0;
    uint16_t expected[4];
    SrUpd77c25State initial, final;
    uint32_t counters[5], expected_counters[5];
    memcpy(&initial, live, sizeof initial);
    for (unsigned path = 0; path < 2; ++path) {
        memcpy(live, &initial, sizeof initial);
        for (unsigned j = 0; j < 5; ++j) counters[j] = UINT32_MAX - i - j;
        memcpy(g_sr_dsp1_projection_stats, counters, sizeof counters);
        CHECK(sr_dsp1_project06_begin(&cpu, 6) == cart.dsp1);
        sr_dsp1_project06_submit(cart.dsp1, (uint16_t)i, (uint16_t)(i * 5003u), (uint16_t)~i);
        if (!path) {
            expected[0] = sr_dsp1_project06_read(&cpu, 0, 0x7000, 2);
            for (unsigned j = 1; j < 4; ++j)
                expected[j] = sr_dsp1_project06_read(&cpu, cpu.DB, 0x6000, 2);
            memcpy(&final, live, sizeof final);
            memcpy(expected_counters, g_sr_dsp1_projection_stats, sizeof counters);
        } else {
            const CpuState before = cpu;
            uint16_t out[4] = {0};
            CHECK(sr_dsp1_project06_results(&cpu, out));
            CHECK(!memcmp(&before, &cpu, sizeof cpu));
            CHECK(!memcmp(out, expected, sizeof out));
            CHECK(!memcmp(live, &final, sizeof final));
            CHECK(!memcmp(g_sr_dsp1_projection_stats, expected_counters, sizeof counters));
            CHECK(sr_dsp1_project06_begin(&cpu, 6) == cart.dsp1);
            decline();
        }
    }
}

static void rejected_transfers(void) {
    cpu.DB = 0x80;
    g_sr_runner_event_mask = 0;
    sr_dsp1_project06_submit(cart.dsp1, 0, 0, 0x1234);
    uint16_t out[4] = {1, 2, 3, 4};
    CHECK(!sr_dsp1_project06_results(NULL, out));
    CHECK(!sr_dsp1_project06_results(&cpu, NULL));
    g_snes = NULL; decline(); g_snes = &snes;
    cart.type = SR_CART_MAPPING_LOROM; decline(); cart.type = SR_CART_MAPPING_HIROM;
    cart.chip = SR_CART_CHIP_NONE; decline(); cart.chip = SR_CART_CHIP_DSP1;
    cart.dsp1_ops = NULL; decline(); cart.dsp1_ops = &g_dsp1_ops;
    Dsp1 *saved = cart.dsp1;
    cart.dsp1 = NULL; decline(); cart.dsp1 = saved;
    for (unsigned b = 0; b < 256; ++b) {
        if ((b & 0x7f) < 0x20) continue;
        cpu.DB = (uint8_t)b;
        decline();
    }
    cpu.DB = 0x9f;
    cpu.m_flag = 1; decline(); cpu.m_flag = 0;
    cpu.emulation = 1; decline(); cpu.emulation = 0;
    for (SrEventMask bit = 1; bit < SR_EVENT_MASK_ERROR; bit <<= 1) {
        g_sr_runner_event_mask = bit;
        decline();
    }
    g_sr_runner_event_mask = 0;
    live->stalled = 1; decline(); live->stalled = 0;
    live->sr = 0; decline();
    live->sr = SR_UPD77C25_SR_RQM | SR_UPD77C25_SR_DRC; decline();
    live->sr = SR_UPD77C25_SR_RQM;
    /* Ordinary reads must still receive the entire original response. */
    CHECK(sr_dsp1_project06_read(&cpu, 0, 0x7000, 2) == 0x8080);
    CHECK(sr_dsp1_project06_read(&cpu, cpu.DB, 0x6000, 1) == 0x34);
    decline(); /* partial word */
    CHECK(sr_dsp1_project06_read(&cpu, cpu.DB, 0x6000, 1) == 0x12);
    decline(); /* $416 */
    CHECK(sr_dsp1_project06_read(&cpu, cpu.DB, 0x6000, 2) == 0);
    decline(); /* $000 */
    CHECK(sr_dsp1_project06_read(&cpu, cpu.DB, 0x6000, 2) == 0x0f0f);
    live->pc = 0x414; live->sr = 0x8000;
    decline(); /* same registers without protocol ownership */
}

static void mirrored_transfers(void) {
    sr_dsp1_project06_submit(cart.dsp1, 0, 0, 0x1234);
    CHECK(sr_dsp1_project06_read(&cpu, 0, 0x7001, 2) == 0x8080);
    CHECK(live->pc == 0x414 && live->dr == 0x1234 && live->sr == 0x8000);
    /* Low byte on the data port, then a status byte with DRS set. */
    CHECK(sr_dsp1_project06_read(&cpu, 0, 0x6fff, 2) == 0x9034);
    CHECK(live->pc == 0x414 && live->sr == 0x9000);
    CHECK(sr_dsp1_project06_read(&cpu, 0, 0x7000, 2) == 0x9090);
    CHECK(sr_dsp1_project06_read(&cpu, 0, 0x6000, 1) == 0x12);
    CHECK(live->pc == 0x416 && live->sr == 0x8000);
    bus_reads = 0;
}

static void mixed_scalar_transfers(void) {
    sr_dsp1_project06_submit(cart.dsp1, 0x10, 0, 0x1234);
    const uint64_t cycles = live->cycles;
    const uint32_t data = g_sr_dsp1_projection_stats[1];
    const uint32_t status = g_sr_dsp1_projection_stats[2];
    /* An observer can be installed or removed between individual reads. */
    g_sr_runner_event_mask = SR_EVENT_MASK_REGISTER_ACCESS;
    CHECK(sr_dsp1_project06_read(&cpu, 0, 0x7000, 2) == 0x8080);
    CHECK(sr_dsp1_project06_read(&cpu, cpu.DB, 0x6000, 1) == 0x34);
    CHECK(bus_reads == 3 && live->sr == 0x9000 && live->cycles == cycles);
    g_sr_runner_event_mask = 0;
    CHECK(sr_dsp1_project06_read(&cpu, 0, 0x7000, 2) == 0x9090);
    CHECK(sr_dsp1_project06_read(&cpu, cpu.DB, 0x6000, 1) == 0x12);
    CHECK(live->pc == 0x416 && live->dp == 0x1f && live->cycles == cycles + 2);
    CHECK(sr_dsp1_project06_read(&cpu, cpu.DB, 0x6000, 2) == 0x1020);
    CHECK(live->pc == 0 && live->dp == 0x1f && live->cycles == cycles + 5);
    CHECK(sr_dsp1_project06_read(&cpu, cpu.DB, 0x6000, 1) == 0x2f);
    CHECK(sr_dsp1_project06_read(&cpu, 0, 0x7000, 1) == 0x90);
    CHECK(sr_dsp1_project06_read(&cpu, cpu.DB, 0x6000, 1) == 0x1f);
    CHECK(live->pc == 4 && live->sr == 0x8400 && live->cycles == cycles + 9);
    CHECK(bus_reads == 3 && g_sr_dsp1_projection_stats[1] == data + 5u);
    CHECK(g_sr_dsp1_projection_stats[2] == status + 3u);
    /* A word beginning on the high byte must use two ordinary reads. */
    sr_dsp1_project06_submit(cart.dsp1, 0, 0, 0x1234);
    CHECK(sr_dsp1_project06_read(&cpu, 0, 0x6000, 1) == 0x34);
    (void)sr_dsp1_project06_read(&cpu, 0, 0x6000, 2);
    CHECK(bus_reads == 5 && g_sr_dsp1_projection_stats[1] == data + 6u);
    bus_reads = 0;
}

int main(void) {
    snes.cart = &cart;
    cart.type = SR_CART_MAPPING_HIROM;
    if (!cart_attach_dsp1_program(&cart, &program, NULL, 0)) return 1;
    live->cycles = UINT64_MAX - 103;
    for (unsigned i = 0; i < 256; ++i) compare(i);
    rejected_transfers();
    mirrored_transfers();
    mixed_scalar_transfers();
    SrDsp1Program unknown = program;
    unknown.image_sha256 = "unrecognized";
    if (!cart_attach_dsp1_program(&cart, &unknown, NULL, 0)) return 1;
    CHECK(!sr_dsp1_project06_begin(&cpu, 6));
    sr_dsp1_project06_submit(cart.dsp1, 0, 0, 0);
    decline();
    cart_set_chip(&cart, SR_CART_CHIP_NONE);
    return failures != 0;
}
