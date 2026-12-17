/* Exercise each resume point directly, including states restored in the
 * middle of a command. The Go test derives waits.inc from the firmware CFG. */
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include "snesrecomp/dsp1_program.h"

extern const SrDsp1Program reference, g_sr_dsp1_program;
static const uint16_t waits[] = {
#include "waits.inc"
};
#ifndef CASES
#define CASES 4096
#endif

static uint32_t random_word(void) {
    static uint32_t seed = 1;
    seed ^= seed << 13;
    seed ^= seed >> 17;
    seed ^= seed << 5;
    return seed;
}

static void prepare(SrUpd77c25State *s, uint16_t pc, unsigned i) {
    const uint16_t edges[] = {0,0,0,0,1,0xffff,2,0xfffe,0x7fff,0x8000,0x8001,0x4000,0xc000,0x7ffe,0x3fff,0x2000};
    for (size_t j = 0; j < sizeof *s; j += 2) {
        uint32_t u = random_word();
        uint16_t v = (i & 2) && (u & 0x10000) ? edges[u & 15] : (uint16_t)u;
        memcpy((unsigned char *)s + j, &v, 2);
    }
    s->pc = pc;
    s->rp &= 1023;
    s->sr &= ~SR_UPD77C25_SR_RQM;
    s->stalled = 0;
    s->cycles = 0;
    s->flag_a &= 63;
    s->flag_b &= 63;
    if (i & 1) {
        s->sp &= 3;
        s->dr = (i & 8) ? 0 : (uint16_t)i;
        s->product = sr_upd77c25_product(s->k, s->l);
        s->sr = 0;
    }
    if (pc == 4 && (i & 3)) {
        s->dr = (i >> 1) & 255;
        s->acc_b = 0xc0;
    }
    if (pc == 0x38e && (i & 4)) s->acc_b = s->dr; /* continue raster */
    if (pc == 0x4d4 && (i & 4)) { /* include both passing and failing RAM tests */
        s->acc_a = 255;
        s->acc_b = (i & 8) ? 0x5555 : 0xaaaa;
        for (int k = 0; k < 256; ++k)
            s->ram[k] = (k & 1) ? (uint16_t)~s->acc_b : s->acc_b;
    }
}

/* Compare the batch with low-byte/high-byte reads against a separate
 * translation of the firmware. Include overlapping arrays and the
 * outstanding prefetched row, including its exact cycle count. */
static int streams(void) {
    if (!g_sr_dsp1_program.raster || reference.raster) return 1;
    for (unsigned i = 0; i < 512; ++i) {
        SrUpd77c25State a, b;
        prepare(&a, 0x386, i);
        a.sr = SR_UPD77C25_SR_RQM;
        a.dp = 0x2e;
        a.sp &= 3;
        a.ram[0x46] &= ~15u;
        a.acc_a = 0;
        a.product = sr_upd77c25_product(a.k, a.l);
        const unsigned n = 1 + i % 198, cd = i % 3 ? 800 : 2;
        unsigned char expected[1600] = {0}, out[1600] = {0};
        for (unsigned failure = 0; failure < 8; ++failure) {
            memcpy(&b, &a, sizeof a);
            switch (failure) {
            case 0: b.pc = 0x398; break;
            case 1: b.stalled = 1; break;
            case 2: b.sr |= SR_UPD77C25_SR_DRS; break;
            case 3: b.sr = 0; break;
            case 4: b.acc_a++; break;
            case 5: b.dp++; break;
            case 6: b.ram[0x46] |= 1; break;
            }
            SrUpd77c25State before;
            memcpy(&before, &b, sizeof b);
            if (g_sr_dsp1_program.raster(&b, out, out + cd, failure == 7 ? 0 : n) != -1 ||
                memcmp(&before, &b, sizeof b) || memcmp(expected, out, sizeof out)) return 1;
        }
        memcpy(&b, &a, sizeof a);
        int last = g_sr_dsp1_program.raster(&b, out, out + cd, n);
        for (unsigned j = 0; j < n; ++j) {
            for (unsigned k = 0; k < 4; ++k) {
                unsigned dest = j * 4 + (k >= 2 ? cd : 0) + 2 * (k & 1);
                expected[dest] = sr_upd77c25_host_read(&a, 0);
                expected[dest + 1] = sr_upd77c25_host_read(&a, 0);
                reference.run(&a);
            }
        }
        unsigned d = cd + 4 * n - 2;
        if (last != (expected[d] | (expected[d+1] << 8)) ||
            memcmp(expected, out, sizeof out) || memcmp(&a, &b, sizeof a)) {
            fprintf(stderr, "stream %u, %u rows, %03x/%03x cycles %llu/%llu\n", i, n,
                    a.pc, b.pc, (unsigned long long)a.cycles, (unsigned long long)b.cycles);
            return 1;
        }
    }
    return 0;
}

int main(void) {
    if (streams()) return 1;
    unsigned count = sizeof waits / sizeof *waits;
    for (unsigned w = 0; w < count; ++w) {
        for (unsigned i = 0; i < CASES; ++i) {
            SrUpd77c25State a, b;
            prepare(&a, waits[w], i);
            /* A partial access must leave every byte untouched even at a
             * restored wait, before either dispatcher sees the command. */
            a.sr |= SR_UPD77C25_SR_RQM;
            memcpy(&b, &a, sizeof a);
            g_sr_dsp1_program.run(&b);
            if (memcmp(&a, &b, sizeof a)) {
                fprintf(stderr, "partial access changed state at wait %03x case %u\n", waits[w], i);
                return 1;
            }
            a.sr &= ~SR_UPD77C25_SR_RQM;
            memcpy(&b, &a, sizeof a);
            reference.run(&a);
            g_sr_dsp1_program.run(&b);
            if (a.stalled || b.stalled || memcmp(&a, &b, sizeof a)) {
                fprintf(stderr, "wait %03x case %u: exits %03x/%03x, cycles %llu/%llu\n",
                        waits[w], i, a.pc, b.pc, (unsigned long long)a.cycles, (unsigned long long)b.cycles);
                return 1;
            }
        }
    }
    printf("%u waits, %u partial transfers and %u complete states\n", count, count * CASES, count * CASES);
    return 0;
}
