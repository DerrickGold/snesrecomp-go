#include "snesrecomp/gsu.h"
#include <assert.h>
#include <stdio.h>
#include <string.h>

extern const unsigned loops[][3], other, math_enabled, split_head;
static uint8_t ram[2][32769];
static unsigned head, work, attempts, peeks, reductions;

typedef struct {
    SrGsu g;
    unsigned reads;
    uint32_t hash;
} Device;

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    work += count;
    if (kind == SR_GSU_WORK_GUARDED) {
        assert(pc == head && !count);
        ++attempts;
    }
    if (kind == SR_GSU_WORK_SIGNED) ++reductions;
}

static uint8_t read_rom(void *ctx, uint32_t addr) {
    (void)ctx;
    return (uint8_t)(addr * 157u + (addr >> 5));
}

static uint8_t observe(void *ctx, uint32_t addr) {
    Device *d = ctx;
    ++d->reads;
    d->hash = d->hash * 31u + addr + d->g.sfr + d->g.ramaddr;
    for (unsigned i = 0; i < 15; ++i)
        d->hash = d->hash * 31u + d->g.r[i];
    return read_rom(ctx, addr);
}

/* Only immutable bytes may be fetched speculatively. An observer must
 * see the actual latches, and no reads for trips after a side exit. */
bool fixture_peek(const SrGsu *g, uint8_t *dst, unsigned n) {
    const unsigned grants = SR_GSU_RON | SR_GSU_RAN;
    assert(n && dst && (g->scmr & grants) == grants);
    ++peeks;
    unsigned start = (g->r[14] & 0x7fff) + 1u;
    if (g->read != read_rom || n > 32768u - start) return false;
    for (unsigned j = 0; j < n; ++j) dst[j] = read_rom(NULL, start + j);
    return true;
}

enum {
    NORMAL, ALIAS, IMMEDIATE, OBSERVER, ZERO, ONE, DIVERGE,
    NO_RAM, NO_ROM, WRAP, PREFIX, MODES
};

static void run(const unsigned *test, unsigned seed, unsigned cut, unsigned mode) {
    head = test[0];
    unsigned steps = test[1], rom = test[2];
    Device a = {0}, b;
    SrGsu *g = &a.g;
    memset(ram, seed * 17, sizeof ram);
    assert(sr_gsu_init(g, &g_sr_gsu_program, ram[0] + 1, 32768,
                       mode == OBSERVER ? observe : read_rom, &a));
    g->pc = mode == PREFIX ? head - 3 : head;
    g->r[15] = g->pc + 1;
    g->sfr = SR_GSU_GO | (seed << 1);
    g->scmr = SR_GSU_RAN | SR_GSU_RON;
    g->romdr = (uint8_t)(0xe0 + seed);
    g->rambr = seed & 1;
    g->ramaddr = 0xffff;
    for (unsigned j = 0; j < 12; ++j)
        g->r[j] = (uint16_t)(seed * 2989 + j * 629);
    g->r[1] = 0xfffe + (seed & 1);
    g->r[2] = 0x1000 + seed;
    g->r[3] = seed & 2 ? 0x8000 : seed & 4 ? 1 : 0;
    g->r[12] = 5;
    g->r[13] = head;
    g->r[14] = 0x3180 + seed;
    uint16_t probe = (uint16_t)-g->r[3];
    switch (mode) {
        case ALIAS:
            /* The third store aliases LMS via the RAM mirror. Force a
             * nonzero result even when the host input seed is zero. */
            g->r[1] = 0x0200;
            g->r[2] = 0x801c + (seed & 1);
            g->r[3] = g->r[8] = probe = 0;
            g->r[9] = 1;
            memset(g->ram + 0x200, 0, 6);
            break;
        case IMMEDIATE: ++probe; break;
        case OBSERVER: ++probe; break;
        case ZERO: g->r[12] = 0; break;
        case ONE: g->r[12] = 1; break;
        case DIVERGE: g->r[13] = other; break;
        case NO_RAM: g->scmr &= ~SR_GSU_RAN; break;
        case NO_ROM: g->scmr &= ~SR_GSU_RON; break;
        case WRAP: g->r[14] = seed & 1 ? 0x7fff : 0xffff; break;
        case PREFIX: g->r[13] = other; break;
    }
    g->ram[0x20] = (uint8_t)probe;
    g->ram[0x21] = (uint8_t)(probe >> 8);
    memcpy(ram[1], ram[0], sizeof ram[0]);
    memcpy(&b, &a, sizeof b);
    for (unsigned pass = 0; pass < 2; ++pass) {
        /* Compare at the grant boundary, then resume from that exact
         * state, including pending prefixes and a prefetched delay slot. */
        unsigned budget = pass ? 6 * steps + 4 : cut;
        b.g.ram = ram[1] + 1;
        b.g.context = &b;
        work = attempts = peeks = reductions = 0;
        unsigned n = 0;
        while (n < budget && sr_gsu_step(&b.g, 1)) ++n;
        assert(work == n && !attempts && !peeks && !reductions);
        b.g.ram = g->ram;
        b.g.context = &a;
        work = 0;
        unsigned got = sr_gsu_step(g, budget);
        if (got != n || work != n || memcmp(&a, &b, sizeof a) ||
            memcmp(ram[0], ram[1], sizeof ram[0])) {
            fprintf(stderr, "guarded %x mode %u seed %u cut %u pass %u PC %x/%x "
                    "work %u/%u attempts %u peeks %u\n",
                    head, mode, seed, cut, pass, g->pc, b.g.pc, work, n, attempts, peeks);
            assert(0);
        }
        if (!rom) assert(!peeks);
        if (!pass) {
            if (cut < 2 * steps || mode == ONE || mode == DIVERGE || mode == NO_RAM || mode == NO_ROM ||
                (rom && mode == OBSERVER)) assert(!attempts);
            if (cut >= 6 * steps + 4) {
                if (mode == NORMAL || mode == PREFIX) {
                    assert(attempts == 5);
                    assert(math_enabled ? reductions >= attempts : !reductions);
                }
                if (mode == IMMEDIATE) assert(attempts == 1);
                if (mode == ALIAS) assert(attempts == 3 && g->r[12] == 3);
                if (mode == ZERO) assert(attempts >= 2);
                if (rom && mode == OBSERVER) assert(peeks && a.reads == 1);
            }
            if (mode == ZERO && rom && cut >= 100 * steps) assert(peeks > 1);
        }
        assert(!g->fault);
        g->scmr = b.g.scmr = SR_GSU_RAN | SR_GSU_RON;
    }
}

/* Exit 1 finishes four complete laps. Exits 2 and 3 leave on the
 * requested lap, either before or after the only INC R14. */
static void split_exit(unsigned exit, unsigned lap, bool observing, unsigned cut) {
    enum { STEPS = 16, START = 0x1234, INITIAL = 0x86 };
    Device a = {0}, b;
    SrGsu *g = &a.g;
    head = split_head;
    memset(ram, 0, sizeof ram);
    assert(sr_gsu_init(g, &g_sr_gsu_program, ram[0], 32768,
                       observing ? observe : read_rom, &a));
    g->pc = head;
    g->r[15] = head + 1;
    g->sfr = SR_GSU_GO | SR_GSU_Z | SR_GSU_C | SR_GSU_V;
    g->scmr = SR_GSU_RAN | SR_GSU_RON;
    g->r[1] = 0x100;
    g->r[2] = 0x200;
    g->r[3] = exit == 1 ? 5 : lap;
    g->r[12] = 4;
    g->r[13] = head;
    g->r[14] = START;
    g->romdr = INITIAL;
    if (exit == 2) g->ram[0x100 + 2 * (lap - 1)] = 1;
    memcpy(ram[1], ram[0], sizeof ram[0]);
    memcpy(&b, &a, sizeof b);
    b.g.ram = ram[1];
    b.g.context = &b;
    work = attempts = peeks = 0;
    unsigned n = 0;
    while (n < cut && sr_gsu_step(&b.g, 1)) ++n;
    assert(work == n && !attempts && !peeks);
    b.g.ram = g->ram;
    b.g.context = &a;
    work = 0;
    unsigned got = sr_gsu_step(g, cut);
    unsigned full = exit == 1 ? lap : lap - 1;
    unsigned total = full * STEPS + (exit == 2 ? 6 : exit == 3 ? 14 : 0) + 2;
    assert(got == n && work == n && n == (cut < total ? cut : total));
    assert(!g->fault && !memcmp(&a, &b, sizeof a) && !memcmp(ram[0], ram[1], sizeof ram[0]));
    if (cut && cut <= full * STEPS && cut % STEPS == 0) {
        unsigned prev = cut == STEPS ? INITIAL : read_rom(NULL, g->r[14] - 1);
        assert(g->r[0] == (uint16_t)(prev + (g->r[12] ? head : head + 18)));
    }
    if (cut >= 4 * STEPS + 2) {
        unsigned reads = lap - (exit == 2);
        assert(peeks && attempts == (observing ? 0 : lap));
        assert(a.reads == (observing ? reads : 0));
        if (g->r[7] != lap || g->r[8] != reads || g->r[9] != exit) {
            fprintf(stderr, "exit %u lap %u observer %u R7,R8,R9 = %u,%u,%u PC=%x\n",
                    exit, lap, observing, g->r[7], g->r[8], g->r[9], g->pc);
            assert(0);
        }
        assert(g->r[12] == 4 - full && g->r[14] == START + reads);
        assert(g->romdr == (reads ? read_rom(NULL, START + reads) : INITIAL));
    }
}

int main(void) {
    for (unsigned cut = 0; cut <= 4 * 16 + 2; ++cut) {
        for (unsigned obs = 0; obs <= 1; ++obs) {
            split_exit(1, 4, obs, cut);
            for (unsigned lap = 1; lap <= 3; lap += 2) {
                split_exit(2, lap, obs, cut);
                split_exit(3, lap, obs, cut);
            }
        }
    }
    for (unsigned i = 0; loops[i][0]; ++i) {
        unsigned steps = loops[i][1];
        for (unsigned seed = 0; seed < 16; ++seed) {
            for (unsigned mode = 0; mode < MODES; ++mode) {
                for (unsigned cut = 0; cut <= 6 * steps + 4; ++cut)
                    run(loops[i], seed, cut, mode);
            }
            run(loops[i], seed, 100 * steps, ZERO);
        }
    }
}
