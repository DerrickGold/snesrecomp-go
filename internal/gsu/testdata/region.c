/* Exercise an optional drawing replacement and compare it with the
 * compiled instructions using the same device and RAM. */
#include "snesrecomp/gsu.h"
#include <assert.h>
#include <string.h>

static SrGsu g;
static uint8_t ram[32768];
static unsigned offers, accepted, irqs;
enum behavior { DRAW, DECLINE, STALL, BAD_PC, OVERRUN, STOP };
static enum behavior mode;

static uint8_t reader(void *context, uint32_t offset) {
    (void)context;
    (void)offset;
    assert(0 && "unexpected instruction or data fetch");
    return 0;
}

static void irq(void *context, bool raised) {
    assert(context == &g);
    if (raised) {
        ++irqs;
        assert(!(g.sfr & SR_GSU_GO) && (g.sfr & SR_GSU_IRQ));
    }
}

static void launch(uint16_t pc, enum behavior behavior) {
    sr_gsu_reset(&g);
    mode = behavior;
    offers = accepted = irqs = 0;
    memset(ram, 0, sizeof ram);
    sr_gsu_write(&g, 0, 0x303a, SR_GSU_RAN | SR_GSU_RON);
    sr_gsu_write(&g, 0, 0x301e, (uint8_t)pc);
    sr_gsu_write(&g, 0, 0x301f, pc >> 8);
    g.colr = 3;
}

static unsigned draw(void *ctx, SrGsu *s, unsigned budget) {
    assert(ctx == &mode && budget && s != &g);
    ++offers;
    switch (mode) {
    case DECLINE:
        /* Changes to the speculative state are discarded. */
        s->r[0] = 0xffff;
        s->pixels[0].pending = 1;
        sr_gsu_stop(s);
        return 0;
    case STALL: return 1;
    case OVERRUN: return budget + 1;
    case BAD_PC: ++s->pc; return 1;
    case DRAW:
        assert(s->pc == 0x8002 && s->r[1] == 1);
        if (budget < 2) return 0;
        sr_gsu_plot(s);
        ++s->r[1];
        sr_gsu_plot(s);
        ++s->r[1];
        break;
    case STOP:
        assert(s->pc == 0x8030 && budget >= 2);
        sr_gsu_stop(s);
        break;
    }
    ++accepted;
    s->pc += 2;
    s->r[15] += 2;
    return 2;
}

int main(void) {
    assert(sr_gsu_init(&g, &g_sr_gsu_program, ram, sizeof ram, reader, NULL));
    g.irq = irq;
    g.irq_context = &g;
    launch(0x8000, DRAW);
    assert(sr_gsu_step(&g, 8) == 7 && !offers && irqs == 1);
    uint8_t expected[sizeof ram];
    memcpy(expected, ram, sizeof ram);
    assert(expected[0] == 0x60 && expected[1] == 0x60);
    const SrGsu reference = g;

    sr_gsu_set_region_hook(&g, draw, &mode);
    for (unsigned slice = 1; slice <= 8; ++slice) {
        launch(0x8000, DRAW);
        while (g.sfr & SR_GSU_GO) {
            unsigned n = sr_gsu_step(&g, slice);
            assert(n && n <= slice && !g.fault && g.instructions <= 7);
        }
        assert(offers == 1 && accepted == (slice != 1 && slice != 3));
        assert(irqs == 1 && g.instructions == 7 && g.pc == reference.pc);
        assert(g.sfr == reference.sfr && memcmp(g.r, reference.r, sizeof g.r) == 0);
        assert(memcmp(g.pixels, reference.pixels, sizeof g.pixels) == 0);
        assert(!memcmp(ram, expected, sizeof ram));
    }
    launch(0x8000, DRAW);
    g.scmr = SR_GSU_RAN;
    assert(!sr_gsu_step(&g, 7) && !offers);
    g.scmr = SR_GSU_RON;
    assert(sr_gsu_step(&g, 7) == 2 && !offers && g.pc == 0x8002);
    g.scmr |= SR_GSU_RAN;
    assert(sr_gsu_step(&g, 2) == 2 && accepted == 1);
    assert(!ram[0] && g.pixels[0].pending);  /* Pending until RPIX. */
    assert(sr_gsu_step(&g, 3) == 3 && !memcmp(ram, expected, sizeof ram));
    assert(sr_gsu_read(&g, 0x70, 0) == 0x60);

    launch(0x8010, DECLINE);
    g.r[0] = 0x4000;
    g.r[6] = 2;
    assert(sr_gsu_step(&g, 3) == 3 && offers == 1 && !irqs);
    assert(g.r[5] == 1 && !g.pixels[0].pending);
    launch(0x8020, DECLINE);
    assert(sr_gsu_step(&g, 1) == 1 && g.pc == 0x8022);
    assert(sr_gsu_step(&g, 2) == 2 && !offers && g.r[0] == 1);
    launch(0x8022, DECLINE);
    assert(sr_gsu_step(&g, 2) == 2 && offers == 1 && g.r[0] == 1);

    launch(0x8040, DECLINE);
    assert(sr_gsu_step(&g, 4) == 4 && offers == 1 && irqs == 1);

    for (enum behavior b = STALL; b <= OVERRUN; ++b) {
        launch(0x8030, b);
        assert(!sr_gsu_step(&g, 2) && !irqs && !g.instructions);
        assert(g.fault == SR_GSU_BAD_HOOK && g.fault_pc == 0x8030);
        assert(!sr_gsu_step(&g, 2) && offers == 1);
    }
    launch(0x8030, STOP);
    assert(sr_gsu_step(&g, 10) == 2 && irqs == 1 && accepted == 1);
    assert(sr_gsu_read(&g, 0, 0x3031) & 0x80);
    assert(!(g.sfr & SR_GSU_IRQ));
    sr_gsu_set_region_hook(&g, NULL, NULL);
    launch(0x8030, STOP);
    assert(sr_gsu_step(&g, 2) == 2 && irqs == 1 && !offers);
}
