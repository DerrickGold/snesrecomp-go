#define SNESRECOMP_GSU_PROFILE 1
#include "snesrecomp/gsu.h"
#include <assert.h>
#include <stdio.h>
#include <string.h>

extern const unsigned observer_pc;
static uint8_t ram[2][32768];
static unsigned issued, macros, dots, scales;
static bool accept;

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g; (void)pc;
    issued += count;
    if (kind == SR_GSU_WORK_MATH) ++macros;
    if (kind == SR_GSU_WORK_DOT) ++dots;
    if (kind == SR_GSU_WORK_SCALE) ++scales;
}

static uint8_t read_byte(void *ctx, uint32_t address) {
    (void)ctx; (void)address;
    assert(0 && "unexpected ROM read");
    return 0;
}

static uint16_t word(const uint8_t *p, unsigned i) {
    return p[2*i] | ((uint16_t)p[2*i+1] << 8);
}

static void put(uint8_t *p, unsigned i, uint16_t value) {
    p[2*i] = (uint8_t)value;
    p[2*i+1] = (uint8_t)(value >> 8);
}

/* Compare the visible state immediately after FMULT, before TO/ROL.
 * A declined offer discards all edits. An accepted one changes carry. */
typedef struct {
    unsigned offers;
    uint16_t regs[16], flags, latch, output;
} Observation;

static unsigned observe(void *ctx, SrGsu *g, unsigned budget) {
    Observation *o = ctx;
    assert(budget && g->pc == observer_pc && !o->offers);
    ++o->offers;
    memcpy(o->regs, g->r, sizeof o->regs);
    o->flags = g->sfr;
    o->latch = g->ramaddr;
    o->output = word(g->ram, 0x60);
    g->sfr ^= SR_GSU_C;
    g->dst = 5;
    ++g->pc;
    ++g->r[15];
    return accept;
}

/* Reference the per-product truncation separately from both generated
 * paths. Keep stores in order when an output is a future coefficient. */
static int32_t signed_word(uint16_t x) {
    return x < 32768 ? x : (int32_t)x - 65536;
}

static void expected(const SrGsu *g, uint8_t *initial, unsigned out) {
    uint16_t term[3];
    for (unsigned row = 0; row < 3; ++row) {
        for (unsigned i = 0; i < 3; ++i) {
            int32_t p = signed_word(word(initial, 0x20+i)) *
                        signed_word(word(initial, 0x40+row+3*i));
            term[i] = (uint16_t)((uint32_t)p >> 15);
        }
        uint16_t sum = (uint16_t)(term[0] + term[1] + term[2]);
        assert(word(g->ram, out+row) == sum);
        put(initial, out+row, sum);
    }
    assert(g->r[0] == word(initial, out+2));
    assert(g->r[5] == (uint16_t)(term[0] + term[1]));
    assert(g->r[6] == word(initial, 0x48));
    assert(g->ramaddr == 2*(out+2));
}

static void check(unsigned pc, unsigned seed, unsigned cut, bool granted, unsigned prefix) {
    SrGsu g, ref;
    uint8_t initial[256];
    Observation a = {0}, b;
    memcpy(&b, &a, sizeof b);
    memset(ram[0], 0, sizeof ram[0]);
    assert(sr_gsu_init(&g, &g_sr_gsu_program, ram[0], sizeof ram[0], read_byte, NULL));
    sr_gsu_set_region_hook(&g, observe, &a);
    uint32_t state = seed;
    for (unsigned i = 0; i < 128; ++i) {
        state = state * 1664525u + 1013904223u;
        // Include -32768 squared, positive overflow and discarded fractions.
        put(ram[0], i, seed == 0 ? 0x8000 : seed == 1 ? 0x7fff :
              seed == 2 ? (i < 0x40 ? 1 : 0x4000) : (uint16_t)(state >> 16));
    }
    memcpy(initial, ram[0], sizeof initial);
    memcpy(ram[1], ram[0], sizeof ram[0]);
    for (unsigned i = 0; i < 15; ++i) g.r[i] = word(initial, i);
    g.pc = pc;
    g.r[15] = pc + 1;
    g.sfr = SR_GSU_GO | ((seed & 15) << 1) | prefix;
    g.scmr = SR_GSU_RON | (granted ? SR_GSU_RAN : 0);
    memcpy(&ref, &g, sizeof g);
    accept = seed & 1;
    for (unsigned pass = 0; pass < 2; ++pass) {
        unsigned budget = pass ? 96 : cut;
        ref.ram = ram[1];
        ref.region_context = &b;
        issued = macros = dots = scales = 0;
        unsigned n = 0;
        while (n < budget && sr_gsu_step(&ref, 1)) ++n;
        assert(issued == n && !macros && !dots && !scales);
        ref.ram = g.ram;
        ref.region_context = &a;
        issued = 0;
        unsigned got = sr_gsu_step(&g, budget);
        if (got != n || issued != n || memcmp(&g, &ref, sizeof g) ||
            memcmp(ram[0], ram[1], sizeof ram[0]) || memcmp(&a, &b, sizeof a)) {
            fprintf(stderr, "math at %x seed %u cut %u grant %d prefix %x pass %u, PC %x/%x issued %u/%u\n",
                    pc, seed, cut, granted, prefix, pass, g.pc, ref.pc, issued, n);
            assert(0);
        }
        if (!pass && granted && cut >= 71 && pc == 0x8000)
            assert(macros && dots >= 2);
        if (!pass && cut >= 10 && (pc == 0x8300 || pc == 0x8600)) assert(scales);
        if (pc == 0x8400) assert(!scales); // ADC still needs the original carry
        g.scmr = ref.scmr = SR_GSU_RON | SR_GSU_RAN;
    }
    assert(!g.fault && (g.sfr & SR_GSU_IRQ));
    if (pc == 0x8200) assert(a.offers == 1);
    if (pc == 0x8000 || pc == 0x8100)
        expected(&g, initial, pc == 0x8000 ? 0x60 : 0x41);
}

int main(void) {
    for (unsigned seed = 0; seed < 16; ++seed) {
        for (unsigned cut = 0; cut <= 72; ++cut) {
            check(0x8000, seed, cut, true, 0);
            check(0x8100, seed, cut, true, 0);
            check(0x8200, seed, cut, true, 0);
        }
        check(0x8000, seed, 96, false, 0); // retry after RAM ownership changes
        for (unsigned cut = 0; cut <= 12; ++cut) {
            check(0x8300, seed, cut, true, 0);
            check(0x8400, seed, cut, true, 0);
            check(0x8500, seed, cut, true, 0);
            check(0x8600, seed, cut, true, 0);
            check(0x800e, seed, cut, true, SR_GSU_ALT1); // LMULT entry
            check(0x800f, seed, cut, true, 0); // TO after FMULT
            check(0x8010, seed, cut, true, 0); // rotate with external carry
        }
    }
}
