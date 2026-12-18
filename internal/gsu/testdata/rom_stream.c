#include "snesrecomp/gsu.h"
#include <assert.h>
#include <stdio.h>
#include <string.h>

extern const unsigned streams[][5];
static uint8_t ram[2][131073];
static unsigned work, root, iterations, copies, copied, stride;

typedef struct {
    SrGsu g;
    uint32_t reads, hash;
} Device;

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    work += count;
    if (kind == SR_GSU_WORK_ROM_STREAM) {
        assert(!count && pc == root);
        ++iterations;
    }
}

static uint8_t byte_at(uint32_t offset) {
    return (uint8_t)((offset >> 2) ^ (offset * 157u));
}

static uint8_t read_rom(void *opaque, uint32_t offset) {
    Device *d = opaque;
    ++d->reads;
    d->hash = d->hash * 31 + offset;
    return byte_at(offset);
}

static uint8_t observe(void *opaque, uint32_t offset) {
    Device *d = opaque;
    d->hash = d->hash * 131 + d->g.sfr + d->g.ramaddr;
    for (unsigned j = 0; j < 15; ++j)
        d->hash = d->hash * 31 + d->g.r[j];
    return read_rom(opaque, offset);
}

/* The test double only accepts the ordinary reader. Preserve the same
 * address trace as scalar reads, including the final prefetch. The real
 * cart/pager implementation lives in the shared runtime. */
bool fixture_stream(const SrGsu *g, uint8_t *dst, unsigned n) {
    assert(n && n <= 48 && !(n % stride));
    assert(g->rombr < 0x60 && (g->scmr & SR_GSU_RAN) && (g->scmr & SR_GSU_RON));
    unsigned first = (g->r[14] & 0x7fff) + 1;
    if (g->read != read_rom || first + n > 32768) return false;
    for (unsigned j = 0; j < n; ++j) dst[j] = read_rom(g->context, first + j);
    ++copies;
    copied += n;
    return true;
}

static void run(unsigned i, unsigned seed, unsigned budget, unsigned mode) {
    const unsigned *s = streams[i];
    root = s[0];
    stride = s[2];
    Device a = {0}, b;
    SrGsu *g = &a.g;
    memset(ram, seed * 39, sizeof ram);
    assert(sr_gsu_init(g, &g_sr_gsu_program, ram[0] + 1, 32768u << (seed % 3),
                       mode == 1 ? observe : read_rom, &a));
    g->pc = root;
    g->r[15] = root + 1;
    g->sfr = SR_GSU_GO | (seed * 2);
    g->scmr = SR_GSU_RON | SR_GSU_RAN;
    g->rambr = seed & 1;
    g->ramaddr = 0xfffe;
    for (unsigned j = 0; j < 13; ++j)
        g->r[j] = 0x7fff - j * 3247 - seed * 4591;
    g->r[1] = 0x7ffe + seed;
    g->r[7] = 0xfffd + seed;
    g->r[13] = root;
    g->r[14] = 0x2185 + seed * 17;
    g->romdr = 0x80 | seed;
    g->r[s[3]] = seed & 4 ? 0 : 5;
    switch (mode) {
        case 2: g->r[s[3]] = 1; break;
        case 3: g->r[14] = 0xfffe; break;
        case 4: g->r[14] = 0x7ffe; break;
        case 5: g->scmr &= ~SR_GSU_RAN; break;
        case 6: g->scmr &= ~SR_GSU_RON; break;
        case 7: g->r[13] = 0x83f0; break;
        case 8: g->r[13] = root + 5; break; /* actual fill */
    }
    memcpy(&b, &a, sizeof b);
    b.g.ram = ram[1] + 1;
    b.g.context = &b;
    unsigned n = 0;
    while (n < budget && sr_gsu_step(&b.g, 1)) ++n;
    work = iterations = copied = copies = 0;
    assert(sr_gsu_step(g, budget) == n);
    assert(work == n && copied == iterations * stride);
    if (!mode) {
        assert(!!copies == (budget >= 2 * s[1]));
        if ((seed & 4) && budget >= 100 * s[1]) assert(copies > 1);
    } else if (mode != 3 && mode != 4) {
        assert(!copies);
    }
    b.g.ram = g->ram;
    b.g.context = &a;
    if (memcmp(&a, &b, sizeof a) || memcmp(ram[0], ram[1], sizeof ram[0])) {
        fprintf(stderr, "case %u seed %u budget %u mode %u\n", i, seed, budget, mode);
        assert(0);
    }
}

int main(void) {
    for (unsigned i = 0; streams[i][0]; ++i)
        for (unsigned seed = 0; seed < 16; ++seed) {
            unsigned step = streams[i][1];
            for (unsigned budget = 0; budget <= step * 3 + 1; ++budget)
                run(i, seed, budget, 0);
            for (unsigned mode = 0; mode <= (i ? streams[i][4] ? 7u : 6u : 8u); ++mode)
                run(i, seed, step * 101, mode);
        }
}
