/* Test-only, one-op-at-a-time execution of the synthetic LoROM labels.
 * Keep the caller's full remaining budget visible to region hooks. */
#include "snesrecomp/gsu_ops.h"
#include <assert.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

extern const uint8_t test_rom[65536], test_labels[131072];
extern void scalar_op(SrGsu *, unsigned op, uint16_t arg);

/* Compute carry and overflow independently of the generated arithmetic.
 * Subtraction carries when no borrow is required. ALT3 selects a register
 * comparison for SUB and an immediate with carry for ADD. */
static void scalar_arithmetic(SrGsu *g, unsigned op) {
    unsigned n = op & 15;
    bool sub = op >= 0x60, a = fx_a(g), b = fx_b(g);
    bool compare = sub && a && b;
    int32_t x = g->r[g->src], y = b && !compare ? n : g->r[n];
    int32_t sx = (x ^ 0x8000) - 32768, sy = (y ^ 0x8000) - 32768;
    int adjustment = sub ? -(a && !compare && !fx_c(g)) : (a && fx_c(g));
    int32_t wide = (sub ? x - y : x + y) + adjustment;
    int32_t signed_wide = (sub ? sx - sy : sx + sy) + adjustment;
    uint16_t result = (uint16_t)wide;
    fx_flag(g, SR_GSU_C, sub ? wide >= 0 : wide > 65535);
    fx_flag(g, SR_GSU_V, signed_wide < -32768 || signed_wide > 32767);
    fx_flag(g, SR_GSU_Z, result == 0);
    fx_flag(g, SR_GSU_S, result >= 32768);
    if (!compare) fx_put(g, g->dst, result);
    fx_clear(g);
}

static unsigned scalar_run(SrGsu *g, unsigned budget) {
    unsigned left = budget;
    bool local = false;
    while (left && !g->fault && (g->sfr & SR_GSU_GO)) {
        uint32_t pc = g->pc;
        /* The original page emitter checks PBR when entering dispatch.
         * A local LJMP can reach its slot before the next bank check. */
        if (!local && g->pbr >= 0x60) {
            g->fault = SR_GSU_BAD_BANK;
            g->fault_pc = pc;
            break;
        }
        if (pc >= sizeof test_labels || !test_labels[pc]) {
            g->fault = SR_GSU_MISSING_CODE;
            g->fault_pc = pc;
            break;
        }
        if (test_labels[pc] == 2) {
            unsigned n = sr_gsu_offer_region(g, left);
            if (n || g->fault) {
                left -= n;
                local = false;
                continue;
            }
        }
        unsigned base = (pc >> 16) * 32768u, op = test_rom[base + (pc & 32767u)];
        bool short_arg = (op >= 0xa0 && op < 0xb0);
        bool imm = short_arg || op >= 0xf0;
        bool ram = (op >= 0x30 && op < 0x3c) || (op >= 0x40 && op <= 0x4c) ||
                   op == 0x90 || (imm && (fx_a(g) || fx_b(g)));
        if (ram && !(g->scmr & SR_GSU_RAN)) break;
        unsigned bytes = op >= 0xf0 ? 2 : short_arg || (op >= 5 && op < 16);
        uint16_t arg = 0;
        if (bytes && (g->r[15] != (uint16_t)(pc + 1) || g->pbr != pc >> 16))
            arg = fx_literal(g, bytes);
        else for (unsigned j = 0; j < bytes; ++j)
            arg |= test_rom[base + ((pc + j + 1) & 32767u)] << (8*j);
        g->r[15] += bytes;
        uint32_t next = ((uint32_t)g->pbr << 16) | g->r[15];
        g->jump = false;
        if (op >= 0x50 && op < 0x70) scalar_arithmetic(g, op);
        else scalar_op(g, op, arg);
        if (!g->jump) ++g->r[15];
        g->pc = next;
        --left;
        local = next == pc + 1 + bytes && next >> 8 == pc >> 8;
    }
    return budget - left;
}

typedef struct { unsigned reads, irqs, offers, accepted, digest; } Events;

static uint8_t read_rom(void *ctx, uint32_t offset) {
    Events *e = ctx;
    assert(offset < sizeof test_rom);
    ++e->reads;
    e->digest = e->digest * 31 + offset;
    return test_rom[offset];
}

static void irq(void *ctx, bool raised) {
    if (raised) ++((Events *)ctx)->irqs;
}

static unsigned offer(void *ctx, SrGsu *g, unsigned budget) {
    Events *e = ctx;
    ++e->offers;
    e->digest = e->digest * 31 + g->pc + 257 * budget + g->sfr;
    for (unsigned i = 0; i < 16; ++i) e->digest = e->digest * 31 + g->r[i];
    if (g->pc != 0x8183 || budget < 2) return 0;
    ++e->accepted;
    fx_clear(g);  /* Two NOPs. */
    g->pc += 2;
    g->r[15] += 2;
    return 2;
}

static uint32_t random_word(void) {
    static uint32_t state = 0x7d134baa;
    state ^= state << 13;
    state ^= state >> 17;
    state ^= state << 5;
    return state;
}

static bool equal(const SrGsu *a, const SrGsu *b) {
    for (unsigned i = 0; i < 2; ++i) {
        const SrGsuPixel *x = &a->pixels[i], *y = &b->pixels[i];
        if (x->block != y->block || x->pending != y->pending ||
            memcmp(x->colors, y->colors, sizeof x->colors)) return false;
    }
    return a->pc == b->pc && !memcmp(a->r, b->r, sizeof a->r) &&
        a->sfr == b->sfr && a->cbr == b->cbr && a->ramaddr == b->ramaddr &&
        a->scbr == b->scbr && a->scmr == b->scmr && a->ram_size == b->ram_size &&
        a->clsr == b->clsr && a->bramr == b->bramr && a->cfgr == b->cfgr &&
        a->pbr == b->pbr && a->rombr == b->rombr && a->rambr == b->rambr &&
        a->colr == b->colr && a->por == b->por && a->romdr == b->romdr &&
        a->src == b->src && a->dst == b->dst && a->jump == b->jump &&
        a->starting == b->starting && a->instructions == b->instructions &&
        a->fault == b->fault && a->fault_pc == b->fault_pc &&
        !memcmp(a->ram, b->ram, a->ram_size);
}

int main(void) {
    /* Native and scalar paths share this conversion. Check every encoding
     * independently, including the wrapped negative byte values. */
    for (int x = -128; x <= 127; ++x)
        assert(fx_signed8((uint8_t)x) == x);

    SrGsuProgram scalar = g_sr_gsu_program;
    scalar.run = scalar_run;
    static uint8_t ram[2][131072];
    Events actual = {0}, expected = {0};
    for (unsigned i = 0; i < sizeof ram[0]; ++i)
        ram[0][i] = ram[1][i] = random_word();
    for (unsigned pc = 0; pc < sizeof test_labels; ++pc) {
        if (!test_labels[pc]) continue;
        /* Run each arithmetic root with both carry inputs, every first
         * slice from one to eight instructions, and a full uninterrupted run. */
        static const uint16_t operands[][2] = {
            {0, 0}, {0, 1}, {0x7fff, 1}, {0x8000, 1}, {0xffff, 1},
            {0x7fff, 0xffff}, {0x8000, 0x8000}, {0xffff, 0xffff}
        };
        bool arithmetic = ((pc >= 0x8700 && pc < 0x8a00) || (pc >= 0x8c00 && pc < 0x9000)) && !(pc & 15);
        unsigned extra = arithmetic ? 2 * 9 * (sizeof operands / sizeof operands[0]) : 0;
        for (unsigned trial = 0; trial < 32 + extra; ++trial) {
            SrGsu g;
            assert(sr_gsu_init(&g, &g_sr_gsu_program, ram[0], 32768u << (trial % 3), read_rom, &actual));
            g.pc = pc;
            g.pbr = pc >> 16;
            g.irq = irq;
            g.irq_context = &actual;
            sr_gsu_set_region_hook(&g, offer, &actual);
            g.sfr = SR_GSU_GO | (random_word() & 0x1e);
            g.scmr = SR_GSU_RON | SR_GSU_RAN | (random_word() & 0x27);
            g.scbr = random_word();
            g.por = random_word() & 31;
            g.colr = random_word();
            g.rambr = random_word() & 1;
            g.romdr = random_word();
            for (unsigned i = 0; i < 15; ++i) g.r[i] = random_word();
            g.r[12] = trial % 9;
            g.r[13] = pc;
            g.r[15] = pc + 1;
            if (trial >= 8 && trial < 24) {
                g.sfr |= ((trial & 3) << 8) | (trial & 4 ? SR_GSU_WITH : 0);
                g.src = trial & 15;
                g.dst = 15 - g.src;
            }
            if (pc == 0x8070 || pc == 0x80fe) {
                g.r[0] = 0x8020;
                g.r[8] = trial & 1 ? 1 : 0x60;
            }
            switch (trial) {
            case 24: g.r[13] += 4; break;
            case 25: g.r[15] += 4; g.jump = true; break;
            case 26: g.scmr &= ~SR_GSU_RAN; break;
            case 27: g.scmr &= ~SR_GSU_RON; break;
            case 28: g.sfr |= SR_GSU_ALT1; g.scmr &= ~SR_GSU_RAN; break;
            case 29: g.rombr = 0x60; break;
            case 30: g.starting = true; --g.r[15]; break;
            case 31: g.pbr ^= 1; g.jump = true; break;
            }
            unsigned slices[] = {trial < 8 ? trial + 1 : 32, 1, 13, 127};
            if (trial >= 32) {
                unsigned index = (trial - 32) / 9, slice = (trial - 32) % 9;
                g.r[0] = operands[index / 2][0];
                g.r[1] = operands[index / 2][1];
                g.r[4] = g.r[0];
                fx_flag(&g, SR_GSU_C, index & 1);
                slices[0] = slice ? slice : 32;
            }
            if (pc == 0x8a00) slices[0] = trial + 1;
            if (pc >= 0x8300 && pc < 0x8360 && !(pc & 7)) {
                /* Force odd and even stores across the RAM and Rn wraps.
                 * R0 aliases the stored value, so its case must stay exact. */
                g.r[(pc - 0x8300) / 8] = (trial & 1 ? 0xfffc : 0x7ffc) + (trial >> 1 & 1);
                /* Equal and distinct lanes, near both wraps. Include
                 * budgets ending just before or partway through a word
                 * loop, and a full bank followed by another partial pass. */
                if (pc != 0x8300 && (trial < 8 || trial == 30)) {
                    g.r[0] = trial == 30 && (pc & 8) ? 0x5ac3 : 0x5a5a;
                    g.r[12] = 50;
                    slices[0] = 28 + trial;
                }
                if (trial == 30) {
                    g.r[12] = 0; /* 65,536 iterations plus STOP */
                    slices[0] = 4 * 65536u + 1;
                    g.rambr = 1;
                    g.ram_size = sizeof ram[0];
                }
            }
            SrGsu ref = g;
            ref.program = &scalar;
            ref.ram = ram[1];
            ref.context = ref.irq_context = ref.region_context = &expected;
            for (unsigned s = 0; s < sizeof slices / sizeof slices[0]; ++s) {
                unsigned budget = slices[s];
                unsigned used = sr_gsu_step(&g, budget);
                unsigned want = sr_gsu_step(&ref, budget);
                if (used != want || !equal(&g, &ref) || memcmp(&actual, &expected, sizeof actual)) {
                    fprintf(stderr, "entry %06x trial %u slice %u budget %u, retired %u/%u, "
                            "pc %06x/%06x, flags %04x/%04x, fault %u/%u\n",
                            pc, trial, s, budget, used, want, g.pc, ref.pc,
                            g.sfr, ref.sfr, g.fault, ref.fault);
                    return EXIT_FAILURE;
                }
                if (g.fault || !(g.sfr & SR_GSU_GO)) break;
                /* Restore grants and resume at precisely the stalled op. */
                g.scmr |= SR_GSU_RAN | SR_GSU_RON;
                ref.scmr = g.scmr;
            }
        }
    }
    assert(actual.reads && actual.irqs && actual.accepted && actual.accepted < actual.offers);
}
