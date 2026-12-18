/* Issue the same generated labels one instruction at a time to bypass
 * all sequence lowering. Check both full state and retired guest work. */
#define SNESRECOMP_GSU_PROFILE 1
#include "snesrecomp/gsu.h"
#include <assert.h>
#include <string.h>

static unsigned batched, total;
static uint32_t head;

void sr_gsu_account(const SrGsu *g, uint32_t pc, SrGsuWork kind, unsigned count) {
    (void)g;
    if (kind == SR_GSU_WORK_DIVISION) {
        assert(pc == head);
        batched += count;
    }
    total += count;
}

static uint32_t random_word(void) {
    static uint32_t seed = 7193;
    seed ^= seed << 13;
    seed ^= seed >> 17;
    seed ^= seed << 5;
    return seed;
}

static unsigned compare(SrGsu *g, unsigned budget) {
    SrGsu ref;
    memcpy(&ref, g, sizeof ref);
    total = batched = 0;
    unsigned used = sr_gsu_step(g, budget);
    assert(total == used && used <= budget && !g->fault);
    unsigned fast = batched;
    total = batched = 0;
    unsigned n = 0;
    while (n < budget && sr_gsu_step(&ref, 1)) ++n;
    assert(!batched && used == n && total == n);
    assert(!memcmp(&ref, g, sizeof ref));
    return fast;
}

int main(void) {
    static const uint16_t edge[] = {0, 1, 0x4000, 0x7fff, 0x8000, 0xffff};
    for (unsigned bank = 0; bank < 2; ++bank) {
        head = bank ? 0x183fa : 0x8200;
        const unsigned d = bank ? 11 : 2, q = bank ? 1 : 3;
        for (unsigned i = 0; i < 8192; ++i) {
            SrGsu g = {.program=&g_sr_gsu_program, .pc=head, .pbr=bank,
                       .scmr=SR_GSU_RAN|SR_GSU_RON, .sfr=SR_GSU_GO | (random_word() & 30)};
            for (unsigned j = 0; j < 12; ++j) g.r[j] = random_word();
            g.r[12] = 16;
            g.r[13] = head;
            g.r[15] = head + 1;
            if (i < 216) {
                g.r[0] = edge[i % 6];
                g.r[d] = edge[i / 6 % 6];
                g.r[q] = edge[i / 36];
                g.r[12] = 1;
                /* Observe both exits before STOP, including seven-step
                 * success and eight-step restore paths. */
                unsigned cost = g.r[0] >= g.r[d] ? 7 : 8;
                compare(&g, cost);
                assert(g.pc == head + (cost == 7 ? 8 : 14));
                continue;
            }
            if (i == 216) {
                g.r[12] = 0; /* wraps through all 65,536 iterations */
                assert(compare(&g, 8u * 65536 + 1) > 7u * 65535);
                continue;
            }
            if (i == 217 && !bank) {
                g.pc -= 2;
                g.r[15] -= 2;
                g.r[13] = 0;
                assert(compare(&g, 130) >= 7u * 16);
                continue;
            }
            if (i == 218) {
                g.r[13] += 8; /* wrong back edge, fall into STOP */
                assert(!compare(&g, 130));
                continue;
            }
            if (i == 219) g.sfr |= SR_GSU_ALT2;
            if (i == 220) g.src = 7;
            if (i == 221) g.dst = 7;
            if (i == 222) g.sfr |= SR_GSU_WITH;
            compare(&g, i % 133);
            compare(&g, 133);
        }
    }
}
