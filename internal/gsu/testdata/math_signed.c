#define SNESRECOMP_GSU_PROFILE 1
#include "snesrecomp/gsu.h"
#include <assert.h>
#include <stdio.h>
#include <string.h>

extern const unsigned base, shared, hook, edge, starts[];
static uint8_t ram[2][32768];
static unsigned issued, fused;

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g; (void)pc;
    issued += count;
    if (kind == SR_GSU_WORK_SIGNED) {
        assert(!count);
        ++fused;
    }
}

static uint8_t read_byte(void *ctx, uint32_t address) {
    (void)ctx; (void)address;
    assert(0 && "unexpected ROM read");
    return 0;
}

typedef struct {
    uint16_t flags, sum;
    bool accept, offered;
} Observation;

static unsigned observe(void *ctx, SrGsu *g, unsigned budget) {
    Observation *o = ctx;
    assert(g->pc == hook && budget && !o->offered);
    o->offered = true;
    o->flags = g->sfr;
    o->sum = g->r[0];
    g->r[0] ^= 0x8181;
    g->sfr ^= SR_GSU_C;
    ++g->pc;
    ++g->r[15];
    return o->accept;
}

static int byte(uint16_t v) {
    return (int)((v & 255u) ^ 128u) - 128;
}

static void run(unsigned pc, unsigned seed, unsigned cut, unsigned prefix) {
    static const uint16_t values[] = {
        0x0080, 0xff80, 0x007f, 0x80ff, 0x7fff, 0x8000, 0xffff, 0x0000,
        0x8101, 0x0081, 0x0180, 0xff01, 0x0001, 0x8080, 0x00ff, 0xff7f
    };
    SrGsu g, ref;
    Observation a = {.accept = seed & 1}, b = a;
    memset(ram, seed, sizeof ram);
    assert(sr_gsu_init(&g, &g_sr_gsu_program, ram[0], sizeof ram[0], read_byte, NULL));
    sr_gsu_set_region_hook(&g, observe, &a);
    g.scmr = SR_GSU_RON | SR_GSU_RAN;
    g.sfr = SR_GSU_GO | ((seed & 15u) << 1) | prefix;
    g.pc = pc;
    g.r[15] = pc + 1;
    uint32_t state = seed;
    for (unsigned j = 0; j < 15; ++j) {
        state = state * 1664525u + 1013904223u;
        g.r[j] = seed < 16 ? values[(seed + 3*j) & 15] : (uint16_t)(state >> 16);
    }
    /* Signed low bytes only. The high byte of a wrapping double
     * is the low byte of the original subtotal shifted right by seven. */
    uint16_t sum = byte(g.r[0]) * byte(g.r[1]) + g.r[2];
    uint16_t result = byte(sum >> 7) * byte(g.r[3]) + g.r[4];
    uint16_t subtotal = byte(g.r[1]) * byte(g.r[2]) + g.r[3];
    uint16_t diff = byte(g.r[3]) * byte(g.r[4]) - subtotal;
    uint16_t reused = byte(diff >> 7) * byte(g.r[6]) + subtotal;
    memcpy(&ref, &g, sizeof ref);
    for (unsigned pass = 0; pass < 2; ++pass) {
        unsigned n = 0, budget = pass ? 32 : cut;
        ref.ram = ram[1];
        ref.region_context = &b;
        issued = fused = 0;
        while (n < budget && sr_gsu_step(&ref, 1)) ++n;
        assert(issued == n && !fused);
        ref.ram = g.ram;
        ref.region_context = &a;
        issued = 0;
        unsigned got = sr_gsu_step(&g, budget);
        if (got != n || issued != n || memcmp(&g, &ref, sizeof g) ||
            memcmp(ram[0], ram[1], sizeof ram[0]) || memcmp(&a, &b, sizeof a)) {
            fprintf(stderr, "signed math at %x seed %u cut %u prefix %x pass %u, PC %x/%x issued %u/%u\n",
                    pc, seed, cut, prefix, pass, g.pc, ref.pc, issued, n);
            assert(0);
        }
        if (!pass && !prefix && cut >= 12 && (pc == base || pc == edge || pc == shared)) assert(fused);
    }
    assert(!g.fault && (g.sfr & SR_GSU_IRQ));
    if (pc == base && !prefix) assert(g.r[0] == result);
    if (pc == shared) assert(g.r[0] == reused && g.r[5] == subtotal);
    if (pc == hook - 2) assert(a.offered && a.sum == sum);
}

int main(void) {
    for (unsigned seed = 0; seed < 32; ++seed)
        for (unsigned cut = 0; cut <= 13; ++cut) {
            for (unsigned i = 0; starts[i]; ++i)
                run(starts[i], seed, cut, 0);
            run(base, seed, cut, SR_GSU_ALT1);
            run(base + 1, seed, cut, SR_GSU_ALT1);
            run(base + 3, seed, cut, 0);
            run(edge + 16, seed, cut, 0);
        }
}
