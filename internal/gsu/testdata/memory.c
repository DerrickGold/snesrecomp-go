/* Compare RAM, board state and observed effects at every slice boundary.
 * The reference always steps by one so no multi-op region can run. */
#include "snesrecomp/gsu.h"
#include <assert.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

extern const uint16_t memory_entries[];
extern const unsigned aligned_ram;
_Alignas(2) static uint8_t ram[2][131072 + 2], pattern[sizeof ram[0]];
static unsigned events, hooks, stalls;
static const SrGsu *current;

static uint8_t read_rom(void *ctx, uint32_t addr) {
    (void)ctx;
    uint32_t physical = (current->rambr * 65536u + current->ramaddr) & (current->ram_size - 1u);
    events = events * 31u + addr;
    events = events * 31u + current->ramaddr + (current->rambr << 16);
    events = events * 31u + current->ram[physical];
    return (uint8_t)(addr ^ (addr >> 8));
}

static unsigned at_nop(void *ctx, SrGsu *g, unsigned budget) {
    (void)ctx;
    assert(budget);
    ++hooks;
    uint32_t i = (g->rambr * 65536u + g->ramaddr) & (g->ram_size - 1);
    events = events * 31u + i + 257u * g->ram[i];
    if (!(g->r[1] & 1)) return 0;
    g->ramaddr += 2;
    g->rambr ^= 1;
    g->r[0] ^= 0x55aa;
    ++g->pc;
    ++g->r[15];
    return 1;
}

static void compare(SrGsu *g, SrGsu *ref, unsigned budget) {
    uint32_t start = g->pc;
    events = 0;
    current = g;
    unsigned used = sr_gsu_step(g, budget), seen = events;
    events = 0;
    current = ref;
    unsigned expected = 0;
    while (expected < budget && sr_gsu_step(ref, 1)) ++expected;
    uint8_t *other = ref->ram;
    ref->ram = g->ram;
    if (used != expected || seen != events || g->fault ||
        memcmp(g, ref, sizeof *g) || memcmp(ram[0], ram[1], sizeof ram[0])) {
        fprintf(stderr, "PC %04x RAM %u bank %u budget %u retired %u/%u "
                "next %04x/%04x latch %04x/%04x\n", start, g->ram_size,
                g->rambr, budget, used, expected, g->pc, ref->pc,
                g->ramaddr, ref->ramaddr);
        abort();
    }
    ref->ram = other;
}

static void run(uint16_t pc, unsigned size, unsigned bank, unsigned trial, unsigned budget) {
    static const uint16_t edge[] = {0, 1, 0x7ffe, 0x7fff, 0x8000, 0x8001, 0xfffe, 0xffff};
    /* Misalign the allocation independently of the guest address. */
    unsigned offset = aligned_ram ? 0 : (trial >> 1) & 1;
    SrGsu g, ref;
    assert(sr_gsu_init(&g, &g_sr_gsu_program, ram[0] + offset, size, read_rom, NULL));
    sr_gsu_set_region_hook(&g, at_nop, NULL);
    g.pc = pc;
    g.sfr = SR_GSU_GO | (trial & 1 ? SR_GSU_Z : SR_GSU_C);
    g.scmr = SR_GSU_RON | (budget ? SR_GSU_RAN : 0);
    g.rambr = bank;
    g.ramaddr = 0xfffd;
    g.r[0] = 0x75a2;
    g.r[1] = edge[trial % 8];
    g.r[2] = g.r[1] + trial / 8; /* same word, swapped lanes, forward overlap */
    g.r[3] = bank ^ 1;
    g.r[4] = 0x3971;
    g.r[15] = pc + 1;
    memcpy(&ref, &g, sizeof ref);
    ref.ram = ram[1] + offset;
    for (unsigned i = 0; i < 2; ++i) memcpy(ram[i], pattern, sizeof pattern);

    compare(&g, &ref, budget ? budget : 64);
    if (!budget && (g.sfr & SR_GSU_GO)) {
        ++stalls;
        g.scmr |= SR_GSU_RAN;
        ref.scmr |= SR_GSU_RAN;
    }
    if (g.sfr & SR_GSU_GO) compare(&g, &ref, 64);
    assert(!(g.sfr & SR_GSU_GO));
}

int main(void) {
    SrGsu board;
    assert(sr_gsu_init(&board, &g_sr_gsu_program, ram[0] + 1, 32768, read_rom, NULL) == !aligned_ram);
    SrGsuProgram unknown = g_sr_gsu_program;
    unknown.abi |= 1u << 17;
    assert(!sr_gsu_init(&board, &unknown, ram[0], 32768, read_rom, NULL));

    uint32_t seed = 91;
    for (unsigned i = 0; i < sizeof pattern; ++i) {
        seed = seed * 1664525u + 1013904223u;
        pattern[i] = seed >> 24;
    }
    for (const uint16_t *p = memory_entries; *p; ++p) {
        for (unsigned size = 32768; size <= 131072; size *= 2)
            for (unsigned bank = 0; bank < 2; ++bank)
                for (unsigned trial = 0; trial < 24; ++trial) {
                    /* Exercise every possible cut at the snippet heads and
                     * a full slice at each interior entry. */
                    if (!(*p & 63))
                        for (unsigned n = 0; n <= 16; ++n) run(*p, size, bank, trial, n);
                    run(*p, size, bank, trial, 64);
                }
    }
    assert(stalls && hooks);
}
