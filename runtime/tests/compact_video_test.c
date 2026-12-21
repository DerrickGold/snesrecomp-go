#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/runtime.h"
#include "snesrecomp/game/trace.h"
#include "runner_state_internal.h"
#include "runner_internal.h"
#include "recomp_hw.h"
#include "snes/ppu.h"
#include "snes/snes.h"
#include "clock_vram_internal.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

const DispatchEntry g_dispatch_table[] = {{0}};
const unsigned g_dispatch_table_count = 0;
void RtlApuLock(void) {}
void RtlApuUnlock(void) {}

#define CHECK(test) do { if (!(test)) { fprintf(stderr, "compact video line %d: %s\n", \
    __LINE__, #test); exit(1); } } while (0)

static void observe(uint16 address, uint8 value) { (void)address; (void)value; }

/* Compare every horizontal phase on both sides of the frame, overscan,
 * auto-joy and blanking boundaries against individual register reads. */
static void same_status(void) {
    static const uint16 lines[] = {0, 223, 224, 225, 226, 227, 228, 239, 240, 243, 261};
    unsigned skipped = 0;
    for (unsigned mode = 0; mode < 4; ++mode) {
        g_snes->autoJoyRead = (mode & 1u) != 0;
        g_ppu->frameOverscan = (mode & 2u) != 0;
        for (unsigned i = 0; i < sizeof(lines)/sizeof(lines[0]); ++i) {
            for (unsigned h = 0; h < 1364; ++h) {
                snes_setBeamPosition(g_snes, h, lines[i]);
                const uint8 value = snes_readReg(g_snes, 0x4212);
                const unsigned v = g_snes->vPos;
                Snes reference = *g_snes;
                unsigned n = snes_skipSameStatusReads(g_snes);
                CHECK(n < 16 && g_snes->vPos == v);
                skipped += n;
                for (unsigned j = 0; j < n; ++j)
                    CHECK(snes_readReg(&reference, 0x4212) == value);
                CHECK(reference.hPos == g_snes->hPos && reference.vPos == g_snes->vPos);
                CHECK(reference.autoJoyTimer == g_snes->autoJoyTimer);
                CHECK(reference.inVblank == g_snes->inVblank);
            }
        }
    }
    CHECK(skipped > 100000);
}

static void poll(CpuState *cpu) {
    snes_setBeamPosition(g_snes, 0, 1);
    g_main_cpu_cycles_estimate = 0;
    CHECK(cpu_read8(cpu, cpu->DB, 0x4212) == 0);
    g_sr_runner_event_mask = SR_EVENT_MASK_EXECUTION_BLOCK;
    sr_promoted_poll_beam(0x80);
    cpu_poll_beam(cpu);
    g_sr_runner_event_mask = SR_EVENT_MASK_REGISTER_ACCESS;
    sr_promoted_poll_beam(0x80);
    cpu_poll_beam(cpu);
    g_sr_runner_event_mask = 0;
    g_snes_hardware_read_hook = observe;
    sr_promoted_poll_beam(0x80);
    cpu_poll_beam(cpu);
    g_snes_hardware_read_hook = NULL;
    cpu->DB = 0x7e;
    sr_promoted_poll_beam(0x7e);
    cpu_poll_beam(cpu);
    cpu->DB = 0x80;
    cpu->m_flag = 0;
    cpu_poll_beam(cpu);
    cpu->m_flag = 1;
    CHECK(g_snes->hPos == 64 && g_main_cpu_cycles_estimate == RTL_HARDWARE_ACCESS_CYCLE_ESTIMATE);
    cpu_poll_beam(cpu);
#if SNESRECOMP_COMPACT_SHIPPING && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && \
    !SNESRECOMP_WATCHDOG && !SNESRECOMP_COUNT_WATCHDOG_HEADERS && \
    SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST
    CHECK(g_snes->hPos == 960);
    CHECK(cpu_read8(cpu, cpu->DB, 0x4212) == 0x40);
    CHECK(g_main_cpu_cycles_estimate == 16u * RTL_HARDWARE_ACCESS_CYCLE_ESTIMATE);
    snes_setBeamPosition(g_snes, 0, 1);
    g_main_cpu_cycles_estimate = 0;
    CHECK(cpu_read8(cpu, 0x80, 0x4212) == 0);
    sr_promoted_poll_beam(0x80);
    CHECK(g_snes->hPos == 960 && g_main_cpu_cycles_estimate == 15u * RTL_HARDWARE_ACCESS_CYCLE_ESTIMATE);
#else
    CHECK(g_snes->hPos == 64);
#endif
}

static void transfers(CpuState *cpu) {
    SrPpuWrite writes[] = {{1,13,0},{2,13,0},{0,14,1},{3,14,0},{4,0x32,0},{0,13,1}};
    Ppu *before = malloc(sizeof(Ppu)), *reference = malloc(sizeof(Ppu));
    CHECK(before && reference);
    cpu->A = 0xa512;
    cpu->P = 0xff;
    cpu->ram[1] = 12;
    cpu->ram[2] = 130;
    cpu->ram[3] = 7;
    *before = *g_ppu;
    CpuState saved = *cpu;
    g_main_cpu_cycles_estimate = 0;
    /* Only the final load is out of range. No earlier latch may change. */
    CHECK(!sr_try_ppu_writes(cpu, 0x1ffc, writes, 6));
    CHECK(!sr_try_ppu_writes(cpu, 0x10000, writes, 6));
    writes[4].port = 0;
    CHECK(!sr_try_ppu_writes(cpu, 0, writes, 6));
    writes[4].port = 0x32;
    cpu->DB = 0x40;
    CHECK(!sr_try_ppu_writes(cpu, 0, writes, 6));
    cpu->DB = 0x80;
    cpu->m_flag = 0;
    CHECK(!sr_try_ppu_writes(cpu, 0, writes, 6));
    cpu->m_flag = 1;
    g_sr_runner_event_mask = SR_EVENT_MASK_REGISTER_ACCESS;
    CHECK(!sr_try_ppu_writes(cpu, 0, writes, 6));
    g_sr_runner_event_mask = SR_EVENT_MASK_MEMORY_WRITE;
    CHECK(!sr_try_ppu_writes(cpu, 0, writes, 6));
    g_sr_runner_event_mask = 0;
    g_snes_register_write_hook = observe;
    CHECK(!sr_try_ppu_writes(cpu, 0, writes, 6));
    g_snes_register_write_hook = NULL;
    CHECK(!memcmp(&saved, cpu, sizeof saved) && !memcmp(before, g_ppu, sizeof *before));
    CHECK(g_main_cpu_cycles_estimate == 0);
#if SNESRECOMP_COMPACT_SHIPPING && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER
    for (unsigned v = 0; v <= 255; ++v) {
        *cpu = saved;
        cpu->ram[4] = v;
        *g_ppu = *before;
        g_main_cpu_cycles_estimate = 0;
        for (unsigned i = 0; i < 6; ++i) {
            uint8 value = 0;
            if (!writes[i].zero) {
                value = cpu_read8(cpu, 0, writes[i].offset);
                cpu_write_a_m(cpu, value);
                cpu->_flag_N = value >> 7;
                cpu->_flag_Z = !value;
                cpu->P = (cpu->P & 0x7d) | (value & 0x80) | (!value << 1);
            }
            cpu_write8(cpu, cpu->DB, 0x2100 + writes[i].port, value);
        }
        CpuState expected = *cpu;
        *reference = *g_ppu;
        uint64 cycles = g_main_cpu_cycles_estimate;
        *cpu = saved;
        *g_ppu = *before;
        g_main_cpu_cycles_estimate = 0;
        CHECK(sr_try_ppu_writes(cpu, 0, writes, 6));
        CHECK(!memcmp(&expected, cpu, sizeof expected) && !memcmp(reference, g_ppu, sizeof *reference));
        CHECK(g_main_cpu_cycles_estimate == cycles);
    }
#else
    CHECK(!sr_try_ppu_writes(cpu, 0, writes, 6));
#endif
    free(reference);
    free(before);
}

static void observe_stack(uint32_t offset, uint8_t before, uint8_t after) {
    (void)offset;
    (void)before;
    (void)after;
}

static void interrupt_guards(CpuState cpu) {
    CHECK(!sr_interrupt_stack_ready(NULL));
    CpuState no_ram = cpu;
    no_ram.ram = NULL;
    CHECK(!sr_interrupt_stack_ready(&no_ram));
    cpu.emulation = 1;
    CHECK(!sr_interrupt_stack_ready(&cpu));
    cpu.emulation = 0;
    const SrEventMask masks[] = {
        SR_EVENT_MASK_MEMORY_WRITE, SR_EVENT_MASK_REGISTER_ACCESS,
        SR_EVENT_MASK_EXECUTION_BLOCK, SR_EVENT_MASK_INTERRUPT
    };
    for (unsigned i = 0; i < sizeof masks / sizeof masks[0]; ++i) {
        g_sr_runner_event_mask = masks[i];
        CHECK(!sr_interrupt_stack_ready(&cpu));
    }
    g_sr_runner_event_mask = 0;
    g_snes_wram_write_hook = observe_stack;
    CHECK(!sr_interrupt_stack_ready(&cpu));
    g_snes_wram_write_hook = NULL;
#if SNESRECOMP_COMPACT_SHIPPING && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER
    CHECK(sr_interrupt_stack_ready(&cpu));
#else
    CHECK(!sr_interrupt_stack_ready(&cpu));
#endif
}

static void dma_watched(unsigned channel, const DmaChannel *state) {
    (void)channel;
    (void)state;
}

static void irq_registers(CpuState cpu) {
    g_dma = g_snes->dma;
    g_main_cpu_cycles_estimate = 0;
    CHECK(!sr_begin_irq_writes(NULL, 2, true, true));
    CHECK(!sr_begin_irq_writes(&cpu, 0, true, true));
    cpu.DB = 0x7e;
    CHECK(!sr_begin_irq_writes(&cpu, 2, true, true));
    cpu.DB = 0x80;
    cpu.emulation = 1;
    CHECK(!sr_begin_irq_writes(&cpu, 2, true, true));
    cpu.emulation = 0;
    g_snes_register_write_hook = observe;
    CHECK(!sr_begin_irq_writes(&cpu, 2, true, true));
    g_snes_register_write_hook = NULL;
    g_dma_start_trace_hook = dma_watched;
    CHECK(!sr_begin_irq_writes(&cpu, 2, true, false));
    g_dma_start_trace_hook = NULL;
    const SrEventMask masks[] = {SR_EVENT_MASK_REGISTER_ACCESS, SR_EVENT_MASK_MEMORY_WRITE,
        SR_EVENT_MASK_EXECUTION_BLOCK, SR_EVENT_MASK_INTERRUPT, SR_EVENT_MASK_DMA};
    for (unsigned i = 0; i < sizeof masks / sizeof masks[0]; ++i) {
        g_sr_runner_event_mask = masks[i];
        CHECK(!sr_begin_irq_writes(&cpu, 2, true, true));
    }
    g_sr_runner_event_mask = 0;
    CHECK(!g_main_cpu_cycles_estimate);
#if SNESRECOMP_COMPACT_SHIPPING && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER
    for (unsigned c = 0; c < 8; ++c) {
        for (unsigned off = 0; off < 10; ++off) {
            for (unsigned v = 0; v < 256; ++v) {
                const uint16 reg = (uint16)(0x4300u + 16u*c + off);
                const uint16 word = (uint16)(v | ((v ^ 0xa5u) << 8));
                const Dma before = *g_dma;
                g_main_cpu_cycles_estimate = 0;
                if (v & 1u) cpu_write16(&cpu, cpu.DB, reg, word);
                else {
                    cpu_write8(&cpu, cpu.DB, reg, (uint8)word);
                    cpu_write8(&cpu, cpu.DB, reg + 1u, (uint8)(word >> 8));
                }
                const Dma ref = *g_dma;
                const uint64 cycles = g_main_cpu_cycles_estimate;
                *g_dma = before;
                g_main_cpu_cycles_estimate = 0;
                CHECK(sr_begin_irq_writes(&cpu, (v & 1u) ? 1 : 2, true, false));
                sr_irq_write16(reg, word);
                CHECK(!memcmp(&ref, g_dma, sizeof ref));
                CHECK(cycles == g_main_cpu_cycles_estimate);
            }
        }
    }
#else
    CHECK(!sr_begin_irq_writes(&cpu, 2, true, true));
#endif
}

static unsigned grant, reservations;
static unsigned reserve_test_laps(CpuState *cpu, const uint32 *heads,
                                  unsigned length, unsigned trips) {
    CHECK(cpu && length == 1u && heads[0] == 0x813000u && trips == 256u);
    ++reservations;
    return grant;
}

/* Compare the entire PPU, including latch and dirty-bit state. An
 * incorrect second word write can pass when VRAM starts out zero. */
static void clock_vram(CpuState cpu) {
    static const uint32 heads[] = {0x813000u};
    Ppu *start = malloc(sizeof(Ppu)), *ref = malloc(sizeof(Ppu));
    CHECK(start && ref);
    memset(g_ppu->vram, 0x93, sizeof g_ppu->vram);
    g_ppu->vramIncrement = 1u;
    g_ppu->vramIncrementOnHigh = true;
    g_ppu->vramRemapMode = 0;
    g_ppu->vramPointer = 0xfffcu;
    *start = *g_ppu;
    cpu.DB = 0x80u;
    for (unsigned m = 0; m < 2; ++m) {
        cpu.m_flag = (uint8)m;
        for (unsigned k = 0; k < 4; ++k) {
            cpu.A = k == 0 ? 0 : 0xa735u;
            grant = k == 1 ? 0 : k == 2 ? 3 : 256;
            *g_ppu = *start;
            g_main_cpu_cycles_estimate = 0;
            for (unsigned i = 0; i < grant; ++i) {
                if (m) {
                    cpu_write8(&cpu, cpu.DB, 0x2118, (uint8)cpu.A);
                    cpu_write8(&cpu, cpu.DB, 0x2119, (uint8)cpu.A);
                } else {
                    cpu_write16(&cpu, cpu.DB, 0x2118, cpu.A);
                    cpu_write16(&cpu, cpu.DB, 0x2119, cpu.A);
                }
            }
            *ref = *g_ppu;
            const uint64 cycles = g_main_cpu_cycles_estimate;
            *g_ppu = *start;
            g_main_cpu_cycles_estimate = reservations = 0;
            CHECK(sr_reserve_vram_stores(&cpu, heads, 1, 256, reserve_test_laps) == grant);
            CHECK(reservations == 1 && cycles == g_main_cpu_cycles_estimate);
            CHECK(!memcmp(g_ppu, ref, sizeof *ref));
        }
    }
    for (unsigned i = 0; i < 8; ++i) {
        *g_ppu = *start;
        switch (i) {
        case 0: g_ppu->vramIncrementOnHigh = false; break;
        case 1: g_ppu->vramIncrement = 32; break;
        case 2: g_ppu->vramRemapMode = 1; break;
        case 3: g_snes_register_write_hook = observe; break;
        case 4: g_sr_runner_event_mask = SR_EVENT_MASK_REGISTER_ACCESS; break;
        case 5: g_sr_runner_event_mask = SR_EVENT_MASK_MEMORY_WRITE; break;
        case 6: cpu.DB = 0x7e; break;
        case 7: cpu.DB = 0; cpu.emulation = 1; break;
        }
        *ref = *g_ppu;
        g_main_cpu_cycles_estimate = reservations = 0;
        CHECK(!sr_reserve_vram_stores(&cpu, heads, 1, 256, reserve_test_laps));
        CHECK(!reservations && !g_main_cpu_cycles_estimate && !memcmp(g_ppu, ref, sizeof *ref));
        g_snes_register_write_hook = NULL;
        g_sr_runner_event_mask = 0;
    }
    free(ref);
    free(start);
}

int main(void) {
    uint8 *ram = calloc(1, 0x20000);
    CHECK(ram);
    g_snes = snes_init(ram);
    CHECK(g_snes);
    g_ppu = g_snes->ppu;
    CpuState cpu = {0};
    cpu.ram = ram;
    cpu.m_flag = 1;
    cpu.DB = 0x80;
    interrupt_guards(cpu);
    same_status();
    poll(&cpu);
    transfers(&cpu);
    irq_registers(cpu);
    clock_vram(cpu);
    snes_free(g_snes);
    free(ram);
    return 0;
}
