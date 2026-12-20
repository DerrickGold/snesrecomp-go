#ifndef SNESRECOMP_CLOCK_VRAM_INTERNAL_H
#define SNESRECOMP_CLOCK_VRAM_INTERNAL_H

#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/runtime.h"
#include "recomp_hw.h"
#include "runner_internal.h"
#include "runner_state_internal.h"
#include "snes/ppu.h"
#include "snes/snes.h"

/* The clock owner must stop before ANY observation of the video ports,
 * including scanout or HDMA. Check all other guards before requesting
 * time. The reservation publishes the PC history and cannot be undone. */
static inline unsigned sr_reserve_vram_stores(
        CpuState *cpu, const uint32 *heads, unsigned length, unsigned trips,
        unsigned (*reserve)(CpuState *, const uint32 *, unsigned, unsigned)) {
    if (!cpu || cpu->emulation || !cpu->ram || (cpu->DB & 0x40u) ||
        !g_snes || !g_ppu || g_snes->ram != cpu->ram || g_snes->ppu != g_ppu ||
        g_snes_register_write_hook || g_ppu->vramRemapMode ||
        !g_ppu->vramIncrementOnHigh || g_ppu->vramIncrement != 1u ||
        sr_runner_event_enabled(SR_EVENT_MASK_EXECUTION_BLOCK | SR_EVENT_MASK_MEMORY_WRITE |
                                SR_EVENT_MASK_REGISTER_ACCESS | SR_EVENT_MASK_INTERRUPT))
        return 0;
    const unsigned n = reserve(cpu, heads, length, trips);
    if (!n) return 0;
    /* The normal bus charges one hardware access per STA at either width. */
    g_main_cpu_cycles_estimate += 2u * n * RTL_HARDWARE_ACCESS_CYCLE_ESTIMATE;
    const uint8 lo = (uint8)cpu->A, hi = (uint8)(cpu->A >> 8);
#if defined(SNESRECOMP_PLATFORM_HOOKS)
    if (cpu->m_flag) {
        ppu_dmaVramFast(g_ppu, &lo, 2u * n, 0u);
        return n;
    }
#endif
    for (unsigned i = 0; i < n; ++i) {
        ppu_write(g_ppu, 0x18u, lo);
        /* A word STA $2119 is *not* another full word in VRAM. It
         * preserves the next word's low byte and writes M7SEL. */
        if (!cpu->m_flag) ppu_write(g_ppu, 0x19u, hi);
        ppu_write(g_ppu, 0x19u, lo);
        if (!cpu->m_flag) ppu_write(g_ppu, 0x1au, hi);
    }
    return n;
}
#endif
