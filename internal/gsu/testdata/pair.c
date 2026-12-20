/* Differential check of two translations of the same image. The candidate
 * is the program under test, the reference is the same graph without the
 * optional transformation (its program symbol is renamed by the test).
 * Both start from identical pseudo-random device states and RAM for every
 * root and seed, then run in grants of every size from 1 to PAIR_SLICES.
 * After every grant the returned count, the whole visible device state and
 * all RAM must match. pair_roots.h supplies the image and the roots. */
#include "snesrecomp/gsu.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

extern const SrGsuProgram g_sr_gsu_program, g_sr_gsu_reference;
#include "pair_roots.h"

#ifndef PAIR_SEEDS
#define PAIR_SEEDS 24
#endif
#ifndef PAIR_SLICES
#define PAIR_SLICES 40
#endif
#ifndef PAIR_LIMIT
#define PAIR_LIMIT 6000
#endif

_Alignas(2) static uint8_t ram_a[PAIR_RAM], ram_b[PAIR_RAM];
static SrGsu a, b;
static uint32_t rng;

static unsigned next_random(void) {
    rng ^= rng << 13;
    rng ^= rng >> 17;
    rng ^= rng << 5;
    return rng;
}

static uint8_t reader(void *context, uint32_t offset) {
    (void)context;
    return pair_image[offset % sizeof pair_image];
}

static int fail(const char *what, unsigned root, unsigned seed, unsigned slice, uint64_t at) {
    fprintf(stderr, "mismatch in %s: root %04x seed %u slice %u after %llu instructions\n",
            what, root, seed, slice, (unsigned long long)at);
    fprintf(stderr, "  pc %06x/%06x r15 %04x/%04x sfr %04x/%04x\n",
            (unsigned)a.pc, (unsigned)b.pc, a.r[15], b.r[15], a.sfr, b.sfr);
    for (unsigned i = 0; i < 16; ++i)
        if (a.r[i] != b.r[i]) fprintf(stderr, "  r%u %04x/%04x\n", i, a.r[i], b.r[i]);
    exit(1);
}

#define SAME(field) (a.field == b.field)
static const char *differs(void) {
    if (memcmp(a.r, b.r, sizeof a.r)) return "registers";
    if (!SAME(pc) || !SAME(sfr) || !SAME(cbr) || !SAME(ramaddr)) return "pc, sfr, cbr or ramaddr";
    if (!SAME(pbr) || !SAME(rombr) || !SAME(rambr) || !SAME(scbr) || !SAME(scmr)) return "banks or screen mode";
    if (!SAME(colr) || !SAME(por) || !SAME(cfgr) || !SAME(clsr) || !SAME(bramr)) return "colour or config";
    if (!SAME(src) || !SAME(dst) || !SAME(romdr) || !SAME(starting) || !SAME(jump)) return "selectors, ROM latch or pipeline";
    for (unsigned i = 0; i < 2; ++i) {
        if (a.pixels[i].block != b.pixels[i].block || a.pixels[i].pending != b.pixels[i].pending ||
            memcmp(a.pixels[i].colors, b.pixels[i].colors, sizeof a.pixels[i].colors))
            return "pixel caches";
    }
    if (!SAME(fault) || !SAME(fault_pc) || !SAME(instructions)) return "fault or retired count";
    if (memcmp(ram_a, ram_b, sizeof ram_a)) return "RAM";
    return NULL;
}

static void launch(SrGsu *g, uint8_t *ram, uint16_t pc, unsigned seed) {
    rng = 0x9e3779b9u ^ (seed * 0x85ebca6bu) ^ pc;
    sr_gsu_reset(g);
    for (unsigned i = 0; i < PAIR_RAM; ++i) ram[i] = (uint8_t)next_random();
    /* Optional per-root setup can bias the random state. */
    sr_gsu_write(g, 0, 0x303a, (uint8_t)(SR_GSU_RAN | SR_GSU_RON | (next_random() & 0x27u)));
    sr_gsu_write(g, 0, 0x301e, (uint8_t)pc);
    sr_gsu_write(g, 0, 0x301f, pc >> 8);
    for (unsigned i = 0; i < 15; ++i) g->r[i] = (uint16_t)next_random();
    g->sfr = (uint16_t)((g->sfr & ~0x1eu) | (next_random() & 0x1eu));
    g->colr = (uint8_t)next_random();
    g->por = (uint8_t)(next_random() & 0x0fu);
    g->rambr = next_random() & 1u;
    g->rombr = (uint8_t)(next_random() % 0x60u);
    pair_setup(g, ram, seed);
}

int main(void) {
    if (!sr_gsu_init(&a, &g_sr_gsu_program, ram_a, sizeof ram_a, reader, NULL) ||
        !sr_gsu_init(&b, &g_sr_gsu_reference, ram_b, sizeof ram_b, reader, NULL)) {
        fprintf(stderr, "init failed\n");
        return 1;
    }
    unsigned long long total = 0;
    for (unsigned k = 0; k < sizeof pair_roots / sizeof pair_roots[0]; ++k) {
        const uint16_t root = pair_roots[k];
        for (unsigned seed = 0; seed < PAIR_SEEDS; ++seed) {
            for (unsigned slice = 1; slice <= PAIR_SLICES; ++slice) {
                launch(&a, ram_a, root, seed);
                launch(&b, ram_b, root, seed);
                const char *what = differs();
                if (what) return fail(what, root, seed, slice, 0);
                while ((a.sfr & SR_GSU_GO) && a.instructions < PAIR_LIMIT) {
                    unsigned na = sr_gsu_step(&a, slice), nb = sr_gsu_step(&b, slice);
                    if (na != nb) return fail("grant count", root, seed, slice, a.instructions);
                    if ((what = differs())) return fail(what, root, seed, slice, a.instructions);
                    if (!na) break;
                }
                total += a.instructions;
            }
        }
    }
    printf("pair: %llu instructions matched\n", total);
    return 0;
}
