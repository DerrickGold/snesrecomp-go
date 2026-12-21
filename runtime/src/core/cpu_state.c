/* This file defines the general bus functions, so it sees their real names. */
#define SNESRECOMP_FAST_BUS_IMPLEMENTATION 1
#include "snesrecomp/game/cpu.h"

#include "snesrecomp/game/bootstrap.h"
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/script.h"
#include "snesrecomp/game/trace.h"
#include "snesrecomp/game/runtime.h"
#if SNESRECOMP_ROM_PAGING
#include "snesrecomp/platform_hooks.h"
#endif
#include "recomp_hw.h"
#include "runner_internal.h"
#include "runner_game_module_internal.h"
#include "runner_state_internal.h"
#include "../snes/snes.h"
#include "../snes/cart.h"
#if SNESRECOMP_FAST_BUS_DSP1_WORDS
#include "../snes/dsp1.h"
#endif
#include "../snes/cart_map_internal.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "paired_tail_internal.h"

SNESRECOMP_HOT_BSS CpuState g_cpu;
uint32 g_cpu_wait_pc24;
uint32 g_cpu_wait_resume_pc24;
void (*g_cpu_brk_hook)(CpuState *cpu);
void (*g_cpu_cop_hook)(CpuState *cpu);

uint16 sr_cpu_stack_pointer(void) { return g_cpu.S; }
uint8 sr_cpu_program_bank(void) { return g_cpu.PB; }

enum {
    kDispatchDepthCapacity = 256,
    kDispatchRepeatLimit = 24,
    kMissingDispatchCapacity = 256,
};
typedef struct MissingDispatchWarning {
    uint32 site_pc24;
    uint32 target_pc24;
    uint32 hits;
} MissingDispatchWarning;
static uint32 g_dispatch_depth[kDispatchDepthCapacity];
static unsigned g_dispatch_depth_count;
static MissingDispatchWarning
    g_missing_dispatch_warning[kMissingDispatchCapacity];
static unsigned g_missing_dispatch_warning_count;

#if SR_SCRIPT_FAST
static inline bool script_observed(void) {
#if !SNESRECOMP_MINIMAL_ENTRY_DIAGNOSTICS
    /* A diagnostic-capable build can still run a shipping wrapper with
     * all optional probes off. Never suppress a live check or history. */
    if (g_sr_entry_mx_check_enabled || g_sr_mx_history_enabled || g_sr_trap_function ||
        g_sr_exit_mx_check_enabled || g_sr_exit_stack_check_enabled || g_sr_call_mx_check_enabled)
        return true;
#endif
    return sr_runner_event_enabled(SR_EVENT_MASK_DYNAMIC_DISPATCH | SR_EVENT_MASK_EXECUTION_BLOCK |
        SR_EVENT_MASK_RECOMP_FUNCTION | SR_EVENT_MASK_MEMORY_WRITE | SR_EVENT_MASK_REGISTER_ACCESS);
}
#endif

#if defined(SNESRECOMP_HOT_SCRIPT_CALLS) && SNESRECOMP_HOT_SCRIPT_CALLS
SNESRECOMP_HOT_DISPATCH(sr_script_available)
#endif
bool sr_script_available(CpuState *cpu, unsigned depth) {
#if SR_SCRIPT_FAST
    const int top = g_recomp_stack_top;
    if (!cpu || !cpu->ram || ((uintptr_t)cpu->ram & 1u) || cpu->emulation ||
        cpu->m_flag || cpu->x_flag || cpu->D || cpu->_flag_D ||
        cpu->S < 32u || cpu->S > 0x1fffu || top <= 0 || top >= kRuntimeRecompStackCapacity ||
        !depth || depth > (unsigned)(kRuntimeRecompStackCapacity - top) ||
        depth > kDispatchRepeatLimit || g_dispatch_depth_count > kDispatchRepeatLimit - depth ||
        g_tailcall_context_valid || g_hle_tail_request_depth || g_cpu_owned_unwind_scope ||
        g_sr_paired_tail_owner || script_observed())
        return false;
    /* A matching suspended driver must get the ordinary handoff. Check
     * all possible post-push S values in the reserved window. */
    const PairedTailDriver *parent = g_sr_paired_tail_driver;
    return !parent || parent->cpu != cpu || parent->activation_depth != top ||
           (unsigned)(cpu->S - parent->entry_stack) > 32u;
#else
    (void)cpu; (void)depth;
    return false;
#endif
}

/* Guard the entire generated sequence before its first observable effect.
 * A register or WRAM observer can change the remaining inputs. */
int sr_unobserved_wram(unsigned math) {
    return (!math || g_snes) &&
           !sr_runner_event_enabled(SR_EVENT_MASK_MEMORY_WRITE | SR_EVENT_MASK_REGISTER_ACCESS);
}

/* A closed command component can replace the active dispatch row only
 * while one ordinary paired-tail driver owns it. Keep dynamic tracing,
 * deep recursion and observed transfers on the original dispatch path. */
uint32 *sr_command_frame(CpuState *cpu, uint16 entry_s) {
#if SNESRECOMP_MINIMAL_ACTIVATION_STACK && !SNESRECOMP_SEMANTIC_DISPATCH_TRACE && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER
    const PairedTailDriver *driver = g_sr_paired_tail_driver;
    const unsigned depth = g_dispatch_depth_count;
    if (driver && driver->cpu == cpu && driver->entry_stack == entry_s &&
        driver->activation_depth == g_recomp_stack_top - 1 &&
        depth > 0 && depth <= kDispatchRepeatLimit && !g_sr_paired_tail_owner &&
        !sr_runner_event_enabled(SR_EVENT_MASK_DYNAMIC_DISPATCH | SR_EVENT_MASK_EXECUTION_BLOCK))
        return &g_dispatch_depth[depth - 1];
#else
    (void)cpu;
    (void)entry_s;
#endif
    return NULL;
}

void sr_commit_multiply(uint8 multiplicand, uint16 product, unsigned accesses) {
    g_snes->multiplyA = multiplicand;
    g_snes->multiplyResult = product;
    g_main_cpu_cycles_estimate += accesses * RTL_HARDWARE_ACCESS_CYCLE_ESTIMATE;
}

static int ram_offset(uint8 bank, uint16 address) {
    if (bank == 0x7eu) return address;
    if (bank == 0x7fu) return 0x10000 + address;
    if (address < 0x2000u && (bank <= 0x3fu ||
                              (bank >= 0x80u && bank <= 0xbfu))) {
        return address;
    }
    return -1;
}

static int hardware_register(uint8 bank, uint16 address) {
    return address >= 0x2000u && address < 0x6000u &&
           (bank <= 0x3fu || (bank >= 0x80u && bank <= 0xbfu));
}

static int sram_offset(uint8 bank, uint16 address) {
    uint32 offset;
    if (g_sram == NULL || g_sram_size <= 0) return -1;
    if (g_snes != NULL && g_snes->cart != NULL &&
        g_snes->cart->type == SR_CART_MAPPING_HIROM) {
        const SrCartAddress decoded = sr_cart_map_write_inline(
            SR_CART_MAPPING_HIROM, bank, address, (uint32)g_sram_size);
        return decoded.region == SR_CART_REGION_SRAM ? (int)decoded.offset : -1;
    }
    if (((bank >= 0x70u && bank <= 0x7du) ||
         (bank >= 0xf0u && bank <= 0xfdu)) && address < 0x8000u) {
        offset = ((uint32)(bank & 0x0fu) << 15) | address;
    } else if ((bank <= 0x3fu || (bank >= 0x80u && bank <= 0xbfu)) &&
               address >= 0x6000u && address < 0x8000u) {
        offset = ((uint32)(bank & 0x1fu) << 13) | (address - 0x6000u);
    } else {
        return -1;
    }
    return (int)(offset % (uint32)g_sram_size);
}

/* A cartridge coprocessor can replace either save RAM or a ROM mirror. */
static int chip_window(uint8 bank, uint16 address) {
#if SNESRECOMP_SUPERFX
    /* The Super FX board controls the full bank, including $70:0000.
     * Keep unmapped holes out of the unconditional LoROM fallback too. */
    if (g_snes && g_snes->cart && g_snes->cart->chip == SR_CART_CHIP_SUPERFX)
        return true;
#endif
    return address >= 0x6000u && g_snes != NULL &&
           g_snes->cart != NULL && cart_chip_window(g_snes->cart, bank, address);
}

#if SNESRECOMP_FAST_BUS_DSP1_WORDS
/* Two bytes in the same chip address subrange share one cart decode. The
 * chip still observes both byte transfers in order. */
static inline Cart *chip_word(uint8 bank, uint16 address) {
    if (!chip_window(bank, address)) return NULL;
    Cart *const cart = g_snes->cart;
    /* The last byte of each port can cross into status, ROM or another bank. */
    return cart->dsp1 && ((address + 1u) & (cart_dsp1_select(cart) - 1u)) ? cart : NULL;
}

/* Decode both complete ports before touching the device or the guest.
 * The emitter proves the stores use the same DB as both reads. */
int sr_promoted_raster(CpuState *cpu, uint32 status, uint32 data,
                       uint32 ab, uint32 cd, uint32 rows) {
    if ((g_sr_runner_event_mask & ~SR_EVENT_MASK_ERROR) || !rows ||
        ((status ^ data) >> 16) || (status & 0x400000u) ||
        ((ab | cd) & 1u) || ab >= 0x2000u || cd >= 0x2000u ||
        rows > (0x2000u - (ab > cd ? ab : cd)) / 4u)
        return -1;
    Cart *cart = chip_word((uint8)(status >> 16), (uint16)status);
    if (!cart || chip_word((uint8)(data >> 16), (uint16)data) != cart ||
        !cart->dsp1_ops || !cart->dsp1_ops->raster ||
        !(status & cart_dsp1_select(cart)) || (data & cart_dsp1_select(cart)))
        return -1;
    return cart->dsp1_ops->raster(cart->dsp1, cpu->ram + ab, cpu->ram + cd, rows);
}
#endif

/* An upper half-bank holds ROM unless WRAM or a small LoROM DSP-1
 * replaces it. Return -1 to send those reads to the general path. */
static inline int32 rom_half_offset(uint8 bank, uint16 address) {
#if SNESRECOMP_ROM_SHADOW
    (void)bank; (void)address;
    return -1;  /* a shadowed ROM checks every read against its copy */
#else
    const Cart *cart;
    uint32 raw, size;
    if (address < 0x8000u || (uint8)(bank - 0x7eu) <= 1u || g_snes == NULL) return -1;
    cart = g_snes->cart;
    if (cart == NULL || (size = cart->romSize) == 0u) return -1;
    const SrCartMapping mapping = cart_bank_mapping(cart, bank);
    if (mapping == SR_CART_MAPPING_HIROM) {
#if SNESRECOMP_SUPERFX
        if (cart_chip_window(cart, bank, address)) return -1;
#endif
        raw = ((uint32)(bank & 0x3fu) << 16) | address;
    } else if (mapping == SR_CART_MAPPING_LOROM) {
        if (cart_chip_window(cart, bank, address)) return -1;
        raw = ((uint32)(bank & 0x7fu) << 15) | (address & 0x7fffu);
    } else return -1;
    return (int32)sr_cart_wrap_offset(raw, size);
#endif
}

int sr_bus_read_rom_span(uint8 bank, uint16 address, void *dest, uint32 length) {
    /* Check both boundaries. A mapped offset can wrap in the middle of
     * a guest bank on a cartridge whose size is not a power of two. */
    const int32 offset = rom_half_offset(bank, address);
    if (offset < 0 || !dest || !length || length > 0x10000u - address ||
        length > g_snes->cart->romSize - (uint32)offset) return 0;
    if (g_rom) {
        memcpy(dest, g_rom + offset, length);
        return 1;
    }
#if SNESRECOMP_ROM_PAGING
    sr_platform_rom_copy((uint32)offset, dest, length);
    return 1;
#else
    return 0;
#endif
}

int sr_bus_peek_rom_span(uint32 start, void *dest, uint32 length) {
#if SNESRECOMP_ROM_SHADOW
    (void)start; (void)dest; (void)length;
    return 0;
#else
    if (!g_snes || !g_snes->cart || !dest || !length ||
        start > 0xffffffu || length > 0x1000000u - start) return 0;
    const Cart *cart = g_snes->cart;
    const uint8 bank = (uint8)(start >> 16);
    const uint16 address = (uint16)start;
    /* The unbroken upper HiROM window also covers lower halves.
     * Else stay in a single ROM half-bank, away from WRAM and I/O. */
    const SrCartMapping mapping = cart_bank_mapping(cart, bank);
    const bool linear = mapping == SR_CART_MAPPING_HIROM && bank >= 0xc0u &&
        (cart->type == SR_CART_MAPPING_HIROM || length <= 0x10000u - address);
    if (!linear &&
        (bank == 0x7eu || bank == 0x7fu || address < 0x8000u ||
         length > 0x10000u - address)) return 0;
    if (cart_chip_window(cart, bank, address)) return 0;
    const SrCartAddress mapped = sr_cart_map_read_inline(
        mapping, bank, address, cart->romSize, 0);
    if (mapped.region != SR_CART_REGION_ROM || length > cart->romSize - mapped.offset)
        return 0;
    if (g_rom) {
        memcpy(dest, g_rom + mapped.offset, length);
        return 1;
    }
#if SNESRECOMP_ROM_PAGING && SNESRECOMP_ROM_PEEK
    return sr_platform_rom_peek(mapped.offset, dest, length);
#else
    return 0;
#endif
#endif
}

static inline uint8 rom_byte_at(uint32 offset) {
#if SNESRECOMP_ROM_PAGING
    return RtlReadRomByteAt(offset);
#else
    return g_rom[offset];
#endif
}

static void pace_hardware(uint16 address) {
    g_main_cpu_cycles_estimate += RTL_HARDWARE_ACCESS_CYCLE_ESTIMATE;
    if (address >= 0x2140u && address <= 0x217fu) {
        // A port access/poll is a short CPU instruction sequence, not 256
        // CPU cycles. Large catch-up quanta can skip an IPL execute-token
        // acknowledgement before uploaded code replaces the output latch.
        // The frame timeline still owns long-term APU/audio advancement.
        g_apu_pace_cycles_estimate += RTL_APU_PORT_ACCESS_CYCLE_ESTIMATE;
    }
}

/* Share the mapped tails outside the four hot accessors on compact
 * targets. Other builds can still specialize them by direction/width. */
#if SNESRECOMP_SHARED_BUS && SNESRECOMP_FAST_BUS > 1 && SNESRECOMP_COMPACT_SHIPPING
#define SR_BUS_MAPPED NOINLINE
#else
#define SR_BUS_MAPPED inline
#endif

static SR_BUS_MAPPED void bus_write_observed(uint8 *memory, uint32 offset,
        uint16 value, SrMemoryRegion region, unsigned width) {
    uint16 old = memory[offset];
    if (width == 2u) old |= (uint16)memory[offset + 1u] << 8;
    memory[offset] = (uint8)value;
    if (width == 2u) memory[offset + 1u] = (uint8)(value >> 8);
    sr_runner_emit_memory_write(g_snes, region, offset, old, value, width);
}

/* A negative operation is a read. Every possible unsigned byte/word
 * write, including zero and $ffff, fits in the nonnegative range. */
enum { kBusRead = -1 };

static SR_BUS_MAPPED uint8 bus_mapped_byte(uint8 bank, uint16 address, int32 operation) {
    if (chip_window(bank, address)) {
        if (operation == kBusRead) return cart_read(g_snes->cart, bank, address);
        cart_write(g_snes->cart, bank, address, (uint8)operation);
        return 0;
    }
    const int offset = sram_offset(bank, address);
    if (offset >= 0) {
        if (operation == kBusRead) return g_sram[offset];
        if (sr_runner_event_enabled(SR_EVENT_MASK_MEMORY_WRITE))
            bus_write_observed(g_sram, (uint32)offset, (uint8)operation, SR_MEMORY_SRAM, 1u);
        else
            g_sram[offset] = (uint8)operation;
        return 0;
    }
    if (operation != kBusRead) return 0;
#if SNESRECOMP_ROM_SHADOW || SNESRECOMP_ROM_PAGING
    return RomReadByte(((uint32)bank << 16) | address);
#else
    return *RomPtr(((uint32)bank << 16) | address);
#endif
}

SNESRECOMP_HOT_CODE(cpu_read8)
uint8 cpu_read8(CpuState *cpu, uint8 bank, uint16 address) {
    int offset = ram_offset(bank, address);
    if (offset >= 0) return cpu->ram[offset];
    {
        const int32 rom = rom_half_offset(bank, address);
        if (rom >= 0) return rom_byte_at((uint32)rom);
    }
    if (hardware_register(bank, address)) {
        pace_hardware(address);
#if SNESRECOMP_FAST_BUS > 1 && SNESRECOMP_COMPACT_SHIPPING
        if ((address & 0xfffeu) == 0x4216u && g_snes &&
            !sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS))
            return (uint8)(g_snes->multiplyResult >> (8u * (address & 1u)));
#endif
        return ReadReg(address);
    }
    return bus_mapped_byte(bank, address, kBusRead);
}

static SR_BUS_MAPPED uint16 bus_mapped_word(CpuState *cpu, uint8 bank, uint16 address,
                                             int32 operation) {
#if SNESRECOMP_FAST_BUS_DSP1_WORDS
    Cart *const chip = chip_word(bank, address);
    if (chip != NULL) {
        const bool status = (address & cart_dsp1_select(chip)) != 0u;
        if (operation == kBusRead) {
            if (chip->dsp1_ops->read_word && !sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS))
                return chip->dsp1_ops->read_word(chip->dsp1, status);
            const uint8 low = chip->dsp1_ops->read(chip->dsp1, status);
            const uint8 high = chip->dsp1_ops->read(chip->dsp1, status);
            return (uint16)low | ((uint16)high << 8);
        }
        if (chip->dsp1_ops->write_word &&
            !sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS | SR_EVENT_MASK_MEMORY_WRITE)) {
            chip->dsp1_ops->write_word(chip->dsp1, status, (uint16)operation);
        } else {
            chip->dsp1_ops->write(chip->dsp1, status, (uint8)operation);
            chip->dsp1_ops->write(chip->dsp1, status, (uint8)(operation >> 8));
        }
        return 0;
    }
#endif
    /* Re-decode each byte. The second can cross into a new region or bank. */
    const uint8 next_bank = (uint8)(bank + (address == 0xffffu));
    const uint16 next = (uint16)(address + 1u);
    if (operation == kBusRead) {
        const uint8 low = cpu_read8(cpu, bank, address);
        return (uint16)low | ((uint16)cpu_read8(cpu, next_bank, next) << 8);
    }
    cpu_write8(cpu, bank, address, (uint8)operation);
    cpu_write8(cpu, next_bank, next, (uint8)(operation >> 8));
    return 0;
}
#undef SR_BUS_MAPPED

SNESRECOMP_HOT_CODE(cpu_read16)
uint16 cpu_read16(CpuState *cpu, uint8 bank, uint16 address) {
    int offset = ram_offset(bank, address);
    if (offset >= 0 && offset + 1 < kSnesWramSize) {
        return (uint16)cpu->ram[offset] |
               ((uint16)cpu->ram[offset + 1] << 8);
    }
    if (hardware_register(bank, address) && address != 0xffffu) {
        pace_hardware(address);
#if SNESRECOMP_FAST_BUS > 1 && SNESRECOMP_COMPACT_SHIPPING
        if (address == 0x4216u && g_snes && !sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS))
            return g_snes->multiplyResult;
#endif
        return ReadRegWord(address);
    }
    if (address != 0xffffu) {
        /* A bank-local word can still wrap at the physical end of an
         * irregular image. Re-decode each byte there. */
        const int32 rom = rom_half_offset(bank, address);
        if (rom >= 0 && (uint32)rom + 1u < g_snes->cart->romSize) {
#if SNESRECOMP_ROM_PAGING
            if (!g_rom) {
#if SNESRECOMP_ROM_WORD_ACCESS
                return sr_platform_rom_read16((uint32)rom);
#else
                uint8 word[2];
                sr_platform_rom_copy((uint32)rom, word, sizeof word);
                return (uint16)word[0] | ((uint16)word[1] << 8);
#endif
            }
#endif
            return (uint16)g_rom[rom] | ((uint16)g_rom[rom + 1] << 8);
        }
    }
    return bus_mapped_word(cpu, bank, address, kBusRead);
}

#if SNESRECOMP_FAST_BUS && SNESRECOMP_ROM_PAGING && defined(SNESRECOMP_FAST_BUS_HIROM_SIZE) && !SNESRECOMP_ROM_SHADOW && !SNESRECOMP_SUPERFX
SNESRECOMP_HOT_DISPATCH(sr_bus_read8_paged_hirom)
uint8 sr_bus_read8_paged_hirom(CpuState *cpu, uint8 bank, uint16 address) {
    if (address >= 0x8000u && (uint8)(bank - 0x7eu) > 1u) {
        const uint32 offset = (((uint32)(bank & 0x3fu) << 16) | address) &
                              (SNESRECOMP_FAST_BUS_HIROM_SIZE - 1u);
        return g_rom ? g_rom[offset] : sr_platform_rom_read8(offset);
    }
    return cpu_read8(cpu, bank, address);
}
#endif

#if SNESRECOMP_FAST_BUS
SNESRECOMP_HOT_DISPATCH(sr_bus_read16_fallback)
uint16 sr_bus_read16_fallback(CpuState *cpu, uint8 bank, uint16 address) {
#if defined(SNESRECOMP_FAST_BUS_HIROM_SIZE) && !SNESRECOMP_ROM_SHADOW && !SNESRECOMP_SUPERFX
    if (address >= 0x8000u && address != 0xffffu && (uint8)(bank - 0x7eu) > 1u) {
        const uint32 offset = (((uint32)(bank & 0x3fu) << 16) | address) &
                              (SNESRECOMP_FAST_BUS_HIROM_SIZE - 1u);
        const uint32 next = (offset + 1u) & (SNESRECOMP_FAST_BUS_HIROM_SIZE - 1u);
#if SNESRECOMP_ROM_PAGING
        if (!g_rom) {
            // A whole-bank power-of-two image can only wrap at $ffff,
            // which is excluded above. Smaller images still need two reads.
#if SNESRECOMP_FAST_BUS_HIROM_SIZE < 65536
            if (!next) {
                const uint8 low = sr_platform_rom_read8(offset);
                return (uint16)(low | ((uint16)sr_platform_rom_read8(next) << 8));
            }
#endif
#if SNESRECOMP_ROM_WORD_ACCESS
            return sr_platform_rom_read16(offset);
#else
            uint8 word[2];
            sr_platform_rom_copy(offset, word, sizeof word);
            return (uint16)(word[0] | ((uint16)word[1] << 8));
#endif
        }
#endif
        return (uint16)(g_rom[offset] | ((uint16)g_rom[next] << 8));
    }
#endif
    return cpu_read16(cpu, bank, address);
}

/* Bank zero: low RAM first, then whatever else the address is. */
SNESRECOMP_HOT_CODE(sr_bus0_read8)
uint8 sr_bus0_read8(CpuState *cpu, uint16 address) {
    if (address < 0x2000u) return cpu->ram[address];
    return cpu_read8(cpu, 0u, address);
}

SNESRECOMP_HOT_CODE(sr_bus0_read16)
uint16 sr_bus0_read16(CpuState *cpu, uint16 address) {
    if (address < 0x1fffu) return (uint16)(cpu->ram[address] | (cpu->ram[address + 1u] << 8));
    return cpu_read16(cpu, 0u, address);
}

SNESRECOMP_HOT_CODE(sr_bus0_read16_dp)
uint16 sr_bus0_read16_dp(CpuState *cpu, uint16 address) {
    if (address < 0x1fffu) return (uint16)(cpu->ram[address] | (cpu->ram[address + 1u] << 8));
    const uint8 low = cpu_read8(cpu, 0u, address);
    return (uint16)low | ((uint16)cpu_read8(cpu, 0u, (uint16)(address + 1u)) << 8);
}

/* The general functions raise the memory-write event, so a watched build stays
 * on them. */
SNESRECOMP_HOT_CODE(sr_bus0_write8)
void sr_bus0_write8(CpuState *cpu, uint16 address, uint8 value) {
    if (address < 0x2000u && !sr_runner_event_enabled(SR_EVENT_MASK_MEMORY_WRITE)) {
        cpu->ram[address] = value;
        return;
    }
    cpu_write8(cpu, 0u, address, value);
}

SNESRECOMP_HOT_CODE(sr_bus0_write16)
void sr_bus0_write16(CpuState *cpu, uint16 address, uint16 value) {
    if (address < 0x1fffu && !sr_runner_event_enabled(SR_EVENT_MASK_MEMORY_WRITE)) {
        cpu->ram[address] = (uint8)value;
        cpu->ram[address + 1u] = (uint8)(value >> 8);
        return;
    }
    cpu_write16(cpu, 0u, address, value);
}
#endif

uint8 cpu_read8_at(CpuState *cpu, uint8 bank, uint16 address, uint32 read_site_pc24) {
    if (address != 0x4210u || !hardware_register(bank, address))
        return cpu_read8(cpu, bank, address);
    pace_hardware(address);
    return snes_readReg_at(g_snes, address, read_site_pc24);
}

uint16 cpu_read16_at(CpuState *cpu, uint8 bank, uint16 address, uint32 read_site_pc24) {
    if ((address != 0x420fu && address != 0x4210u) || !hardware_register(bank, address))
        return cpu_read16(cpu, bank, address);
    pace_hardware(address);
    const uint8 low = snes_readReg_at(g_snes, address, read_site_pc24);
    const uint8 high = snes_readReg_at(g_snes, (uint16)(address + 1u), read_site_pc24);
    return (uint16)low | ((uint16)high << 8);
}

SNESRECOMP_HOT_CODE(cpu_write8)
void cpu_write8(CpuState *cpu, uint8 bank, uint16 address, uint8 value) {
    int offset = ram_offset(bank, address);
    if (offset >= 0) {
        if (sr_runner_event_enabled(SR_EVENT_MASK_MEMORY_WRITE)) {
            bus_write_observed(cpu->ram, (uint32)offset, value, SR_MEMORY_WRAM, 1u);
        } else {
            cpu->ram[offset] = value;
        }
        return;
    }
    if (hardware_register(bank, address)) {
        pace_hardware(address);
#if SNESRECOMP_FAST_BUS > 1 && SNESRECOMP_COMPACT_SHIPPING
        if ((address & 0xfffeu) == 0x4202u && g_snes &&
            !sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS)) {
            if (address == 0x4202u) g_snes->multiplyA = value;
            else g_snes->multiplyResult = (uint16)(g_snes->multiplyA * value);
            return;
        }
#endif
        WriteReg(address, value);
        return;
    }
    (void)bus_mapped_byte(bank, address, value);
}

SNESRECOMP_HOT_CODE(cpu_write16)
void cpu_write16(CpuState *cpu, uint8 bank, uint16 address, uint16 value) {
    int offset = ram_offset(bank, address);
    if (offset >= 0 && offset + 1 < kSnesWramSize) {
        if (sr_runner_event_enabled(SR_EVENT_MASK_MEMORY_WRITE)) {
            bus_write_observed(cpu->ram, (uint32)offset, value, SR_MEMORY_WRAM, 2u);
        } else {
            cpu->ram[offset] = (uint8)value;
            cpu->ram[offset + 1] = (uint8)(value >> 8);
        }
        return;
    }
    if (hardware_register(bank, address) && address != 0xffffu) {
        pace_hardware(address);
#if SNESRECOMP_FAST_BUS > 1 && SNESRECOMP_COMPACT_SHIPPING
        if (address == 0x4202u && g_snes && !sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS)) {
            g_snes->multiplyA = (uint8)value;
            g_snes->multiplyResult = (uint16)((uint8)value * (value >> 8));
            return;
        }
#endif
        WriteRegWord(address, value);
        return;
    }
    (void)bus_mapped_word(cpu, bank, address, value);
}

void cpu_state_init(CpuState *cpu, uint8 *ram) {
    memset(cpu, 0, sizeof(*cpu));
    cpu->S = 0x01ffu;
    cpu->P = CPU_P_M | CPU_P_X | CPU_P_I;
    cpu->m_flag = 1u;
    cpu->x_flag = 1u;
    cpu->emulation = 1u;
    cpu->_flag_I = 1u;
    cpu->ram = ram;
}

#if !SNESRECOMP_MINIMAL_ENTRY_DIAGNOSTICS
void cpu_dbg_funcname(const char *name) { (void)name; }
#endif

/* Diagnostic switches are fixed for the process; read each once instead of
 * walking the environment on every suppressed call or dispatch miss. */
static int env_flag_present(int *cached, const char *name) {
    if (*cached < 0) *cached = getenv(name) != NULL;
    return *cached;
}

void sr_indirect_suppressed_log(CpuState *cpu, uint32 site_pc24,
                                uint8 bank, uint16 table_base,
                                uint16 x_register) {
    static int s_indirect_log = -1;
    uint16 address;
    uint16 target;
    if (!env_flag_present(&s_indirect_log, "SNESRECOMP_INDIRECT_LOG")) return;
    address = (uint16)(table_base + x_register);
    target = cpu_read16(cpu, bank, address);
    fprintf(stderr,
            "[indirlog] site=$%06X table=$%02X:%04X X=$%04X target=$%04X m=%u x=%u\n",
            site_pc24 & 0xffffffu, bank, table_base, x_register, target,
            cpu->m_flag & 1u, cpu->x_flag & 1u);
}

static RecompReturn (*dispatch_lookup(CpuState *cpu, uint32 pc24))(CpuState *) {
    unsigned low = 0u;
    unsigned high = g_dispatch_table_count;
    while (low < high) {
        unsigned middle = low + (high - low) / 2u;
        if (g_dispatch_table[middle].pc24 < pc24) low = middle + 1u;
        else high = middle;
    }
    if (low < g_dispatch_table_count && g_dispatch_table[low].pc24 == pc24) {
        unsigned mx = ((cpu->m_flag & 1u) << 1) | (cpu->x_flag & 1u);
        return sr_dispatch_variant(&g_dispatch_table[low], mx);
    }
    return NULL;
}

static RecompReturn (*dispatch_lookup_mirrored_slow(CpuState *cpu, uint32 pc24,
                                                    int *mirrored))(CpuState *) {
    RecompReturn (*function)(CpuState *) = dispatch_lookup(cpu, pc24);
    uint8 bank = (uint8)(pc24 >> 16);
    *mirrored = 0;
    if (function == NULL && (bank < 0x40u ||
                             (bank >= 0x80u && bank < 0xc0u))) {
        function = dispatch_lookup(cpu, pc24 ^ 0x800000u);
        *mirrored = function != NULL;
    }
    return function;
}

#if SNESRECOMP_DISPATCH_CACHE > 0
/* The table is const, so a result depends only on (pc24, M, X).
 * Cache hits and misses to avoid repeated binary searches.
 * Keys carry bit 31 so an empty slot never matches. Bit 30 marks mirroring. */
#ifdef SNESRECOMP_DISPATCH_STATS
unsigned g_sr_dispatch_stats[2];
#endif
enum { kDispatchCacheSize = SNESRECOMP_DISPATCH_CACHE };
static struct {
    uint32 key;
    RecompReturn (*function)(CpuState *);
} s_dispatch_cache[kDispatchCacheSize];

/* Two entries to a set, the more recently used first. Handlers of one table
 * sit a few bytes apart, and folding the address bytes keeps those apart, but
 * two tables in step then share sets: with one entry each they evict each
 * other on every dispatch. */
SNESRECOMP_HOT_TRANSFER(dispatch_cache_miss)
static NOINLINE RecompReturn (*dispatch_cache_miss(CpuState *cpu, uint32 pc24, uint32 key,
                                                   unsigned set, int *mirrored))(CpuState *) {
    RecompReturn (*function)(CpuState *);
    if ((s_dispatch_cache[set + 1u].key & ~0x40000000u) == key) {
        const uint32 stored = s_dispatch_cache[set + 1u].key;
        function = s_dispatch_cache[set + 1u].function;
        *mirrored = (stored >> 30) & 1u;
        s_dispatch_cache[set + 1u] = s_dispatch_cache[set];
        s_dispatch_cache[set].key = stored;
        s_dispatch_cache[set].function = function;
        return function;
    }
#ifdef SNESRECOMP_DISPATCH_STATS
    --g_sr_dispatch_stats[1];
    ++g_sr_dispatch_stats[0];
#endif
    function = dispatch_lookup_mirrored_slow(cpu, pc24, mirrored);
    s_dispatch_cache[set + 1u] = s_dispatch_cache[set];
    s_dispatch_cache[set].key = key | (*mirrored ? 0x40000000u : 0u);
    s_dispatch_cache[set].function = function;
    return function;
}

static inline RecompReturn (*dispatch_lookup_mirrored(CpuState *cpu, uint32 pc24,
                                                      int *mirrored))(CpuState *) {
    const uint32 key = 0x80000000u | ((uint32)(cpu->m_flag & 1u) << 25) |
                       ((uint32)(cpu->x_flag & 1u) << 24) | (pc24 & 0xffffffu);
    const unsigned set = ((pc24 ^ (pc24 >> 8) ^ (pc24 >> 16)) << 1) &
                         (kDispatchCacheSize - 2u);
#ifdef SNESRECOMP_DISPATCH_STATS
    ++g_sr_dispatch_stats[1];
#endif
    if ((s_dispatch_cache[set].key & ~0x40000000u) == key) {
        *mirrored = (s_dispatch_cache[set].key >> 30) & 1u;
        return s_dispatch_cache[set].function;
    }
    return dispatch_cache_miss(cpu, pc24, key, set, mirrored);
}
#else
#define dispatch_lookup_mirrored dispatch_lookup_mirrored_slow
#endif

static int dispatch_source_is_continuation(CpuState *cpu,
                                           uint32 source_pc24) {
    uint8 source_opcode;
    if ((source_pc24 & 0x00ffffffu) == 0x00ffffffu) return 0;
    source_opcode = cpu_read8(cpu, (uint8)(source_pc24 >> 16),
                              (uint16)source_pc24);
    return source_opcode == 0x60u || source_opcode == 0x6bu;
}

#ifdef SNESRECOMP_CALL_STATS
unsigned long long g_sr_call_stats[SR_STAT_COUNT];
#endif

void cpu_dispatch_diagnostic_reset(void) {
    memset(g_missing_dispatch_warning, 0, sizeof(g_missing_dispatch_warning));
    g_missing_dispatch_warning_count = 0u;
}

unsigned cpu_dispatch_missing_warning_count(void) {
    return g_missing_dispatch_warning_count;
}

uint32 cpu_dispatch_missing_warning_hits(uint32 site_pc24,
                                         uint32 target_pc24) {
    unsigned index;
    site_pc24 &= 0xffffffu;
    target_pc24 &= 0xffffffu;
    for (index = 0u; index < g_missing_dispatch_warning_count; ++index) {
        const MissingDispatchWarning *entry =
            &g_missing_dispatch_warning[index];
        if (entry->site_pc24 == site_pc24 &&
            entry->target_pc24 == target_pc24) return entry->hits;
    }
    return 0u;
}

static int missing_dispatch_milestone(uint32 hits) {
    if (hits == 0u) return 0;
    while (hits > 1u && hits % 16u == 0u) hits /= 16u;
    return hits == 1u;
}

static void dispatch_missing_body_warn(CpuState *cpu, uint32 site_pc24,
                                       uint32 target_pc24) {
    static int s_warning_disabled = -1;
    MissingDispatchWarning *entry = NULL;
    unsigned index;
    site_pc24 &= 0xffffffu;
    target_pc24 &= 0xffffffu;
    if (env_flag_present(&s_warning_disabled,
                         "SNESRECOMP_NO_DISPATCH_MISSING_WARNING")) return;
    for (index = 0u; index < g_missing_dispatch_warning_count; ++index) {
        MissingDispatchWarning *candidate =
            &g_missing_dispatch_warning[index];
        if (candidate->site_pc24 == site_pc24 &&
            candidate->target_pc24 == target_pc24) {
            entry = candidate;
            break;
        }
    }
    if (entry == NULL) {
        if (g_missing_dispatch_warning_count >= kMissingDispatchCapacity)
            return;
        entry = &g_missing_dispatch_warning[g_missing_dispatch_warning_count++];
        entry->site_pc24 = site_pc24;
        entry->target_pc24 = target_pc24;
    }
    if (entry->hits != UINT32_MAX) ++entry->hits;
    if (!missing_dispatch_milestone(entry->hits)) return;
    fprintf(stderr,
            "[dispatch-missing] %s site=$%06X target=$%06X M%uX%u "
            "S=$%04X frame=%d has no generated body (hits=%u).\n"
            "[dispatch-missing] A repeated hit usually means a data-driven "
            "script handler is being skipped; run dispatch-census and "
            "regenerate after adding or learning the target.\n",
            g_last_recomp_func != NULL ? g_last_recomp_func : "?",
            site_pc24, target_pc24, cpu->m_flag & 1u, cpu->x_flag & 1u,
            cpu->S, snes_frame_counter, entry->hits);
}

static void record_dispatch(uint32 pc24, uint32 source_pc24, CpuState *cpu,
                            int found, int mirrored, int trapped, int pushed,
                            const char *label) {
    if (sr_runner_event_enabled(SR_EVENT_MASK_DYNAMIC_DISPATCH)) {
        SrRunnerEvent runner_event = {0};
        int continuation = !pushed && dispatch_source_is_continuation(cpu, source_pc24);
        runner_event.type = SR_EVENT_DYNAMIC_DISPATCH;
        runner_event.frame_counter = snes_frame_counter >= 0
            ? (uint64)snes_frame_counter : 0u;
        runner_event.flags =
            (found ? SR_EVENT_DISPATCH_FOUND : 0u) |
            (mirrored ? SR_EVENT_DISPATCH_MIRRORED : 0u) |
            (continuation ? SR_EVENT_DISPATCH_CONTINUATION : 0u) |
            (trapped ? SR_EVENT_DISPATCH_TRAPPED : 0u);
        runner_event.cpu_flags =
            (cpu->m_flag ? SR_CPU_STATE_M_FLAG : 0u) |
            (cpu->x_flag ? SR_CPU_STATE_X_FLAG : 0u) |
            (cpu->emulation ? SR_CPU_STATE_EMULATION : 0u) |
            (cpu->host_return_valid ? SR_CPU_STATE_HOST_RETURN_VALID : 0u);
        runner_event.pc24 = pc24 & 0x00ffffffu;
        runner_event.source_pc24 = source_pc24 & 0x00ffffffu;
        runner_event.register_x = cpu->X;
        runner_event.stack_pointer = cpu->S;
        runner_event.label = label;
        sr_runner_emit_event(g_snes, SR_EVENT_MASK_DYNAMIC_DISPATCH,
                             &runner_event);
    }
}

void cpu_trace_resolved_dispatch(CpuState *cpu, uint32 pc24,
                                 uint32 source_pc24) {
    record_dispatch(pc24 & 0xffffffu, source_pc24 & 0xffffffu, cpu, 1, 0,
                    0, 0, NULL);
}

void cpu_trace_trapped_dispatch(CpuState *cpu, uint32 pc24,
                                uint32 source_pc24) {
    RecompReturn (*function)(CpuState *);
    int mirrored;
    if (!sr_runner_event_enabled(SR_EVENT_MASK_DYNAMIC_DISPATCH)) return;
    pc24 &= 0xffffffu;
    function = dispatch_lookup_mirrored(cpu, pc24, &mirrored);
    record_dispatch(pc24, source_pc24 & 0xffffffu, cpu,
                    function != NULL, mirrored, 1, 0, NULL);
}

void cpu_trace_missing_pushed_target(CpuState *cpu, uint32 pc24,
                                     uint32 source_pc24) {
    int mirrored;
    if (!sr_runner_event_enabled(SR_EVENT_MASK_DYNAMIC_DISPATCH)) return;
    pc24 &= 0xffffffu;
    if (dispatch_lookup_mirrored(cpu, pc24, &mirrored) != NULL) return;
    /* The generated native-stack check proved this word/frame was pushed
     * below the active caller frame. An RTS/RTL opcode alone must not hide
     * its missing handler as an ordinary return continuation. */
    record_dispatch(pc24, source_pc24 & 0xffffffu, cpu, 0, 0, 1, 1, NULL);
}

#if SR_SCRIPT_FAST
#ifdef SNESRECOMP_COMPACT_COLD_ATTRIBUTES
SNESRECOMP_COMPACT_COLD_ATTRIBUTES
#endif
NOINLINE int sr_script_child_routed(CpuState *cpu, uint32 target, uint32 site, uint32 jsr,
                                    uint16 entry_s, uint32 outer_jsr, uint32 outer_target,
                                    uint32 suffix_site, uint16 suffix_base, unsigned increments,
                                    const SrScriptRoutes *routes) {
    /* The script reserved both activations before committing its pushes.
     * Recreate the otherwise absent outer dispatch, including the driver
     * that a nonlocal return from this opaque child may need to adopt. */
    const uint16 child_s = cpu->S;
    const uint16 stack = (uint16)(child_s + 4u);
    const uint8 data_bank = cpu->DB;
    uint8 *const ram = cpu->ram;
    const unsigned depth = g_dispatch_depth_count;
    CpuReturnScope scope;
    cpu->S = stack;
    cpu_return_scope_begin(&scope, cpu, (outer_jsr & 0xff0000u) | (uint16)(outer_jsr + 3u),
                           entry_s, 2u);
    PairedTailDriver driver = {g_sr_paired_tail_driver, cpu, stack, 1, g_recomp_stack_top};
    g_sr_paired_tail_driver = &driver;
    g_dispatch_depth[depth] = outer_target;
    g_dispatch_depth_count = depth + 1;
    const uint32 entry = sr_function_enter_unnamed(cpu, 0);
    cpu->S = child_s;
    /* Outer script ordinals do not describe the nested return path. Reuse
     * prepared entries, but drain the child's tails before touching PHX. */
    const int child = routes
        ? sr_script_resume_routed(cpu, target, site, stack, jsr, NULL, 0, routes)
        : sr_script_resume(cpu, target, site, stack, jsr);
    RecompReturn result;
    if (child >= 0) {
        RecompStackPop();
        result = (RecompReturn)child;
    } else {
        cpu_trace_block(cpu, (jsr & 0xff0000u) | (uint16)(jsr + 3u));
        if (cpu->S == (uint16)(stack - 2u) && cpu->host_return_valid == 1 &&
            (outer_jsr >> 16) == cpu->PB && cpu->DB == data_bank && cpu->ram == ram &&
            g_cpu_return_scope == &scope && !scope.adjusted_return &&
            g_sr_paired_tail_driver == &driver && sr_script_available(cpu, 1) &&
            ram[stack + 1u] == (uint8)(outer_jsr + 2u) &&
            ram[stack + 2u] == (uint8)((outer_jsr + 2u) >> 8)) {
            RecompStackPop();
            g_dispatch_depth_count = depth;
            g_sr_paired_tail_driver = driver.previous;
            cpu_return_scope_end(&scope);
            return -1;
        }
        /* Live-width PLX synchronizes raw P. The subsequent INXs update
         * only lazy N/Z. An opaque child may have changed S or stacked X. */
        const bool narrow = cpu->x_flag != 0;
        const uint16 sign = narrow ? 0x80u : 0x8000u;
        const uint16 old_s = cpu->S;
        cpu->S = (uint16)(old_s + 1u);
        cpu->X = narrow ? cpu_read8(cpu, 0, cpu->S) : cpu_read16(cpu, 0, cpu->S);
        if (!narrow) cpu->S = (uint16)(cpu->S + 1u);
        cpu->_flag_N = !!(cpu->X & sign);
        cpu->_flag_Z = cpu->X == 0;
        cpu_trace_stack_op(cpu, 0, CPU_STACK_OP_PLX, old_s, narrow ? 1 : 2);
        cpu->P = (uint8)((cpu->P & ~0x82u) | (cpu->_flag_N << 7) | (cpu->_flag_Z << 1));
        cpu->X = (uint16)((cpu->X + increments) & (narrow ? 0xffu : 0xffffu));
        cpu->_flag_N = !!(cpu->X & sign);
        cpu->_flag_Z = cpu->X == 0;
        const uint16 address = cpu_read16_bank_wrap(cpu, cpu->PB, (uint16)(suffix_base + cpu->X));
        result = sr_indirect_tail_transfer(cpu, entry, ((uint32)cpu->PB << 16) | address, suffix_site);
    }
    g_dispatch_depth_count = depth;
    while (result == RECOMP_RETURN_TAILCALL &&
           (!g_sr_paired_tail_owner || g_sr_paired_tail_owner == &driver)) {
        g_sr_paired_tail_owner = NULL;
        result = cpu_dispatch_pc_from(cpu, g_tailcall_pc24, g_tailcall_miss_s, g_tailcall_src24);
    }
    g_sr_paired_tail_driver = driver.previous;
    if (result != RECOMP_RETURN_TAILCALL || !g_sr_paired_tail_owner)
        sr_tail_drop_context();
    const int status = sr_call_leave(cpu, &scope, result, (uint16)(stack + 2u));
    return status < 0 ? -2 : status;
}
#endif

#if SNESRECOMP_COMPACT_SHIPPING
#ifdef SNESRECOMP_COMPACT_COLD_ATTRIBUTES
SNESRECOMP_COMPACT_COLD_ATTRIBUTES
#endif
NOINLINE int sr_script_child(CpuState *cpu, uint32 target, uint32 site, uint32 jsr,
                             uint16 entry_s, uint32 outer_jsr, uint32 outer_target,
                             uint32 suffix_site, uint16 suffix_base, unsigned increments) {
#if SR_SCRIPT_FAST
    return sr_script_child_routed(cpu, target, site, jsr, entry_s, outer_jsr, outer_target,
                                  suffix_site, suffix_base, increments, NULL);
#else
    /* This entry is post-commit. A caller must have obtained admission
     * through sr_script_available first, impossible in this configuration. */
    (void)cpu; (void)target; (void)site; (void)jsr; (void)entry_s; (void)outer_jsr;
    (void)outer_target; (void)suffix_site; (void)suffix_base; (void)increments;
    abort();
#endif
}
#endif

#if SR_SCRIPT_FAST
/* A declined hook or an ordinary wrapper has no direct handoff proof.
 * Its transfer must still name this driver and the original request. */
static NOINLINE bool script_wrapper_tail(CpuState *cpu, PairedTailDriver *driver,
                                          uint16 stack, uint64 prior_request) {
    return g_sr_paired_tail_driver == driver && !g_sr_paired_tail_owner &&
           !g_cpu_owned_unwind_scope && !g_hle_tail_request_depth &&
           g_recomp_stack_top == driver->activation_depth &&
           g_tailcall_context_valid && g_tailcall_context_serial &&
           (g_hle_tail_request_serial == prior_request ||
            g_hle_tail_request_serial == g_tailcall_context_serial) &&
           sr_plain_tail_header(&g_tailcall_context, stack, 1) &&
           g_tailcall_miss_s == stack && cpu->S == stack && !script_observed();
}

/* Both script drivers finish nonlocal exits and any outstanding public
 * dispatch here. An adopted tail still belongs to its original owner. */
static NOINLINE int script_finish_dispatch(CpuState *cpu, CpuReturnScope *scope,
                                           PairedTailDriver *driver, RecompReturn result,
                                           uint16 call_stack) {
    while (result == RECOMP_RETURN_TAILCALL &&
           (!g_sr_paired_tail_owner || g_sr_paired_tail_owner == driver)) {
        g_sr_paired_tail_owner = NULL;
        result = cpu_dispatch_pc_from(cpu, g_tailcall_pc24, g_tailcall_miss_s, g_tailcall_src24);
    }
    g_sr_paired_tail_driver = driver->previous;
    if (result != RECOMP_RETURN_TAILCALL || !g_sr_paired_tail_owner)
        sr_tail_drop_context();
    return sr_call_leave(cpu, scope, result, call_stack);
}

/* The normal short-call epilogue in sr_call_leave would only rewrite S
 * to the value already there. Retire both owners even if the hook has
 * ended a scope or installed a pending context. Leave cleanup of a moved
 * stack (including adjusted returns) to the ordinary boundary. */
static inline int script_leave(CpuState *cpu, CpuReturnScope *scope,
                               PairedTailDriver *driver, RecompReturn result, uint16 stack) {
    const uint16 call_stack = (uint16)(stack + 2u);
    if (result == RECOMP_RETURN_NORMAL && cpu->S == call_stack) {
        g_sr_paired_tail_driver = driver->previous;
        sr_tail_drop_context();
        SR_CALL_STAT(SR_STAT_LEAVE_NORMAL);
        cpu_return_scope_end(scope);
        return -1;
    }
    return script_finish_dispatch(cpu, scope, driver, result, call_stack);
}

/* Generated pairs call both arms in the owner. Keep the compatibility
 * path for bindings with separate predicate and body pointers. */
static NOINLINE bool script_invoke_legacy(const SrScriptBinding *binding, CpuState *cpu,
                                         uint32 target, RecompReturn *result) {
    const RecompCompiledEntry entry = {target, 0, 0};
    if (!binding->ready(cpu, entry)) return false;
    *result = binding->body(cpu, entry);
    return true;
}

/* A resolved public entry may carry the dispatcher's ordinary one-use
 * cache. Never substitute script code for a native continuation override,
 * a mirrored entry, or a target hidden by a new observer. */
static inline bool sr_script_exact_tail(CpuState *cpu, const SrScriptRoutes *routes,
                                         uint32 *ordinal, const SrScriptBinding **next) {
    const SrTailcallEntryContext *ctx = &g_tailcall_context;
    if (ctx->native_leaf
            ? ctx->native_leaf_pc != sr_resolved_leaf_key(cpu, g_tailcall_pc24)
            : ctx->native_leaf_pc != 0)
        return false;
    SrNativeContinuationLeaf body = sr_script_route(routes, g_tailcall_pc24, ordinal, next);
    /* A compiled-only caller can either rejoin generated code or continue
     * with an exact public binding on this driver. Keep any other transfer
     * and its one-use selection intact for ordinary dispatch. */
    if (routes && routes->compiled_only && (!body || (!*ordinal && !(next && *next)))) return false;
    if (body) return !ctx->native_leaf || ctx->native_leaf == body;
    int mirrored;
    body = dispatch_lookup_mirrored(cpu, g_tailcall_pc24, &mirrored);
    return body && !mirrored && (!ctx->native_leaf || ctx->native_leaf == body);
}

/* Only the prepared public entry can fuse the prologue and handoff. Any
 * opaque side exit stays under this driver's ordinary return contract. */
#ifdef SNESRECOMP_COMPACT_COLD_ATTRIBUTES
SNESRECOMP_COMPACT_COLD_ATTRIBUTES
#endif
#if SNESRECOMP_SHARED_BUS
SNESRECOMP_HOT_TRANSFER(sr_script_resume_routed)
#endif
NOINLINE int sr_script_resume_routed(CpuState *cpu, uint32 target, uint32 site,
                                     uint16 entry_s, uint32 jsr, SrScriptExit *out,
                                     int admitted_root, const SrScriptRoutes *routes) {
    if ((!out && !routes) ||
        cpu->host_return_valid != 1 || cpu->S >= 0x1ffeu ||
        (target >> 16) != cpu->PB || (jsr >> 16) != cpu->PB ||
        (admitted_root ? cpu->S < 32u || site != jsr : !sr_script_available(cpu, 1)))
        return sr_script_resume(cpu, target, site, entry_s, jsr);
    /* The first guard reserved all possible matching post-push owners.
     * Retain the conservative 32-byte window at this new S as well. */
    if (admitted_root) {
        const PairedTailDriver *parent = g_sr_paired_tail_driver;
        if (parent && parent->cpu == cpu && parent->activation_depth == g_recomp_stack_top &&
            (unsigned)(cpu->S - parent->entry_stack) <= 32u)
            return sr_script_resume(cpu, target, site, entry_s, jsr);
    }
    const SrScriptBinding *binding = NULL;
    SrNativeContinuationLeaf leaf = sr_script_route(routes, target, NULL, &binding);
    if (!out && !binding) return sr_script_resume(cpu, target, site, entry_s, jsr);
    if (!leaf) leaf = sr_lookup_indirect_dispatch(cpu, target);
    if (!leaf) return sr_script_resume(cpu, target, site, entry_s, jsr);

    const uint16 stack = cpu->S;
    const uint8 data_bank = cpu->DB;
    uint8 *const ram = cpu->ram;
    CpuReturnScope scope;
    cpu_return_scope_begin(&scope, cpu, (jsr & 0xff0000u) | (uint16)(jsr + 3u), entry_s, 2u);
    /* The admission guard excluded a suspended owner at this S and depth.
     * Preserve paired return ownership but pass the already resolved public
     * body directly instead of storing and immediately consuming a selector. */
    SR_CALL_STAT(SR_STAT_PAIRED_DRIVER);
    PairedTailDriver driver = {g_sr_paired_tail_driver, cpu, stack, 1, g_recomp_stack_top};
    g_sr_paired_tail_driver = &driver;
    SR_CALL_STAT(SR_STAT_DISPATCH_LEAF);
    const unsigned depth = g_dispatch_depth_count;
    /* Only the first bound entry needs a synthetic token. Each following
     * entry consumes the serial already installed by the previous hook. */
    uint64 initial;
    if (binding) initial = g_tailcall_context_serial = sr_next_tail_serial();
dispatch:
    g_dispatch_depth[depth] = target;
    g_dispatch_depth_count = depth + 1;
    const uint64 prior_request = g_hle_tail_request_serial;
    RecompReturn result;
    bool handed_up = false;
    if (!binding) {
        sr_tail_inherit_return_context(stack, 1);
        initial = g_tailcall_context_serial;
        cpu->host_return_valid = 0;
        result = leaf(cpu);
    } else {
        /* The plain unobserved prologue leaves the same PB and HRV live.
         * Each hook still owns a fresh activation, even on a self-tail. */
        const int slot = g_recomp_stack_top;
        RecompStackPush(NULL);
        SR_CALL_STAT(SR_STAT_ENTER);
        SR_CALL_STAT(SR_STAT_ENTER_TAIL_CONTEXT);
        g_cpu_entry_s[slot] = stack;
        g_cpu_entry_hrv[slot] = 1;
        const bool accepted = binding->invoke
            ? binding->invoke(cpu, target, &result)
            : script_invoke_legacy(binding, cpu, target, &result);
        if (accepted) {
            RecompStackPop();
            /* The bound arm just retired. A plain HLE handoff already
             * checks the driver, depth, stack, header and current serial.
             * Make that proof once before releasing dispatch depth. */
            if (result == RECOMP_RETURN_TAILCALL && g_sr_paired_tail_driver == &driver &&
                sr_plain_hle_handoff(cpu, stack, 1) && !script_observed()) {
                SR_CALL_STAT(SR_STAT_PAIRED_HANDED_UP);
                sr_tail_request(g_tailcall_pc24, stack, g_tailcall_src24);
                handed_up = true;
            } else if (g_hle_tail_request_depth) {
                result = cpu_finish_hle_threaded_return(cpu, result, stack, 1);
            }
        } else {
            /* The guest arm owns the pop. Never retry an opaque predicate. */
            result = binding->declined(cpu, stack | 0x10000u);
        }
    }
    g_dispatch_depth_count = depth;
    if (result != RECOMP_RETURN_TAILCALL)
        return script_leave(cpu, &scope, &driver, result, stack);
    uint32 ordinal = 0;
    const SrScriptBinding *next = NULL;
    const bool chain = handed_up && routes && routes->compiled_only;
    /* Other exits, including a declined predicate, still require the
     * full proof. Validate live guest state and both return bytes for
     * every path, even after a clean handoff. */
    if ((out || chain) && g_cpu_return_scope == &scope &&
        !scope.adjusted_return && g_tailcall_context_serial != initial &&
        (handed_up || script_wrapper_tail(cpu, &driver, stack, prior_request)) &&
        cpu->host_return_valid == 1 && cpu->DB == data_bank &&
        cpu->PB == (target >> 16) && cpu->PB == (g_tailcall_pc24 >> 16) &&
        !cpu->emulation && !cpu->m_flag && !cpu->x_flag && !cpu->D && !cpu->_flag_D &&
        cpu->ram == ram && ram[stack + 1u] == (uint8)(jsr + 2u) &&
        ram[stack + 2u] == (uint8)((jsr + 2u) >> 8) &&
        sr_script_exact_tail(cpu, routes, &ordinal, chain ? &next : NULL)) {
        if (next) {
            /* Plain accepted tails have no selector or transport to apply.
             * Keep the active scope and replace, rather than grow, depth. */
            binding = next;
            target = g_tailcall_pc24;
            initial = g_tailcall_context_serial;
            sr_tail_drop_context();
            SR_CALL_STAT(SR_STAT_DISPATCH_ONCE);
            goto dispatch;
        }
        /* A nested call may chain prepared hooks, but its live destination
         * must never rejoin an ordinal belonging to the outer script. */
        if (out) {
            out->target = g_tailcall_pc24;
            out->site = g_tailcall_src24;
            out->ordinal = ordinal;
            sr_tail_drop_context();
            g_sr_paired_tail_driver = driver.previous;
            cpu_return_scope_end(&scope);
            return -3;
        }
    }
    return script_finish_dispatch(cpu, &scope, &driver, result, (uint16)(stack + 2u));
}

#endif

/* A generated conditional wrapper, entered by a caller that has already
 * written the short return bytes. Mirror its real entry depth so a callback
 * can dispatch recursively, adopt an outer owner or complete a native tail.
 * The live target and widths are checked by generated code, and the depth
 * bound keeps the next entry below the dispatch recursion threshold. */
NOINLINE int sr_script_hle_next(CpuState *cpu, uint32 target, uint32 jsr, uint16 entry_s,
                                bool (*ready)(CpuState *, RecompCompiledEntry),
                                RecompReturn (*body)(CpuState *, RecompCompiledEntry),
                                uint32 *next_target, uint32 *next_site) {
#if SR_SCRIPT_FAST
    if (!ready || !body || !sr_script_available(cpu, 1) || cpu->host_return_valid != 1 ||
        cpu->S >= 0x1ffeu || (target >> 16) != cpu->PB || (jsr >> 16) != cpu->PB)
        return -2;
    const uint16 stack = cpu->S;
    const int slot = g_recomp_stack_top;
    const unsigned depth = g_dispatch_depth_count;
    const uint16 prior_s = g_cpu_entry_s[slot];
    const uint8 prior_hrv = g_cpu_entry_hrv[slot];
    const RecompCompiledEntry entry = {target, 0, 0};
    const uint8 data_bank = cpu->DB;
    uint8 *const ram = cpu->ram;
    CpuReturnScope scope;
    cpu_return_scope_begin(&scope, cpu, (target & 0xff0000u) | (uint16)(jsr + 3u), entry_s, 2u);
    PairedTailDriver driver = {g_sr_paired_tail_driver, cpu, stack, 1, slot};
    g_sr_paired_tail_driver = &driver;
    g_dispatch_depth[depth] = target;
    g_dispatch_depth_count = depth + 1;
    RecompStackPush(NULL);
    g_cpu_entry_s[slot] = stack;
    g_cpu_entry_hrv[slot] = 1;
    if (!ready(cpu, entry)) {
        RecompStackPop();
        g_cpu_entry_s[slot] = prior_s;
        g_cpu_entry_hrv[slot] = prior_hrv;
        g_dispatch_depth_count = depth;
        g_sr_paired_tail_driver = driver.previous;
        cpu_return_scope_end(&scope);
        return -2;
    }
    RecompReturn result = body(cpu, entry);
    RecompStackPop();
    if (result == RECOMP_RETURN_TAILCALL && next_target && next_site && next_target != next_site &&
        g_sr_paired_tail_driver == &driver && sr_plain_hle_handoff(cpu, stack, 1) &&
        g_tailcall_miss_s == stack && g_cpu_return_scope == &scope && !scope.adjusted_return &&
        cpu->host_return_valid == 1 && (target >> 16) == cpu->PB &&
        (g_tailcall_pc24 >> 16) == cpu->PB && cpu->DB == data_bank &&
        cpu->ram == ram && !cpu->emulation && !cpu->m_flag && !cpu->x_flag && !cpu->D &&
        !cpu->_flag_D && ram[stack + 1u] == (uint8)(jsr + 2u) &&
        ram[stack + 2u] == (uint8)((jsr + 2u) >> 8) && !script_observed()) {
        /* A missing handler, mirrored alias or unavailable width must still
         * take the public dispatcher's recovery and reporting path. */
        int mirrored;
        if (dispatch_lookup_mirrored(cpu, g_tailcall_pc24, &mirrored) && !mirrored) {
            SR_CALL_STAT(SR_STAT_PAIRED_HANDED_UP);
            *next_target = g_tailcall_pc24;
            *next_site = g_tailcall_src24;
            sr_tail_drop_context();
            g_dispatch_depth_count = depth;
            g_sr_paired_tail_driver = driver.previous;
            cpu_return_scope_end(&scope);
            return -3;
        }
    }
    if (g_hle_tail_request_depth)
        result = cpu_finish_hle_threaded_return(cpu, result, stack, 1);
    g_dispatch_depth_count = depth;
    return script_leave(cpu, &scope, &driver, result, stack);
#else
    (void)cpu; (void)target; (void)jsr; (void)entry_s; (void)ready; (void)body;
    (void)next_target; (void)next_site;
    return -2;
#endif
}

int sr_script_hle(CpuState *cpu, uint32 target, uint32 jsr, uint16 entry_s,
                  bool (*ready)(CpuState *, RecompCompiledEntry),
                  RecompReturn (*body)(CpuState *, RecompCompiledEntry)) {
    return sr_script_hle_next(cpu, target, jsr, entry_s, ready, body, NULL, NULL);
}

/* A test can ask to hear of every dispatch that the limit below ends. */
#ifdef SNESRECOMP_DISPATCH_LIMIT_HOOK
void SNESRECOMP_DISPATCH_LIMIT_HOOK(void);
#endif

/* Only a deep chain can contain this many calls to the same guest PC. */
static NOINLINE bool dispatch_recursion_limit(uint32 pc24) {
    unsigned matches = 0;
    for (unsigned i = 0; i < g_dispatch_depth_count; ++i) {
        if (g_dispatch_depth[i] == pc24 && ++matches == kDispatchRepeatLimit)
            return true;
    }
    return false;
}

/* Run a body the registry resolved: the recursion guard, the target's bank,
 * an unpaired host return and any live transport, then the body itself. */
static inline RecompReturn dispatch_enter(CpuState *cpu, uint32 pc24,
                                          RecompReturn (*function)(CpuState *),
                                          uint16 miss_restore_stack,
                                          uint32 source_pc24) {
    const unsigned depth = g_dispatch_depth_count;
    if (depth >= kDispatchRepeatLimit && dispatch_recursion_limit(pc24)) {
#ifdef SNESRECOMP_DISPATCH_LIMIT_HOOK
        SNESRECOMP_DISPATCH_LIMIT_HOOK();
#endif
        if (sr_runner_event_enabled(SR_EVENT_MASK_ERROR)) {
            sr_runner_emit_error(
                g_snes, SR_RUNNER_ERROR_DISPATCH_RECURSION_LIMIT,
                SR_EVENT_ERROR_RECOVERABLE, pc24, source_pc24,
                "dispatch-recursion-limit");
        }
        cpu->S = miss_restore_stack;
        return RECOMP_RETURN_NORMAL;
    }
    /* A registry body may be shared with a mirrored bank, but native PB is
     * the actual control-flow target. In particular an unpaired RTL can
     * arrive here with the dispatcher's previous PB still live. Install it
     * on every driver iteration, after any legacy target redirection, before
     * the compiled body reads a PB-relative jump table or executes PHK. */
    cpu->PB = (uint8)(pc24 >> 16);
    cpu->host_return_valid = 0u;
    /* Native HLE continuations select their authored registry body while
     * retaining the unsplit body's live PB/hint, including entry observers.
     * The generated prologue still consumes the independent owner metadata. */
    sr_apply_native_continuation_transport(cpu);
    if (depth < kDispatchDepthCapacity) {
        g_dispatch_depth[depth] = pc24;
        g_dispatch_depth_count = depth + 1;
        RecompReturn result = function(cpu);
        g_dispatch_depth_count = depth;
        return result;
    }
    return function(cpu);
}

static NOINLINE RecompReturn dispatch_once_general(
        CpuState *cpu, uint32 pc24, uint16 miss_restore_stack, uint32 source_pc24,
        RecompReturn (*function)(CpuState *), int mirrored);

#if SNESRECOMP_COMPACT_SHIPPING
/* The compact caller already pushed a native short return. Only defer
 * opening its scope across a plain WRAM or ROM read (no register, chip or
 * bank-wrapping fetch). The child would enter at the next dispatch depth,
 * so equality with the repeat limit already requires a real recursion check. */
#ifdef SNESRECOMP_COMPACT_COLD_ATTRIBUTES
SNESRECOMP_COMPACT_COLD_ATTRIBUTES
#endif
bool sr_can_elide_indexed_call(CpuState *cpu, uint16 pointer) {
#if SNESRECOMP_MINIMAL_ACTIVATION_STACK && SNESRECOMP_MINIMAL_ENTRY_DIAGNOSTICS && \
    !SNESRECOMP_SEMANTIC_DISPATCH_TRACE && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && \
    !SNESRECOMP_WATCHDOG && !SNESRECOMP_COUNT_WATCHDOG_HEADERS && !SNESRECOMP_ROM_SHADOW && \
    SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST
    const PairedTailDriver *parent = g_sr_paired_tail_driver;
    if (cpu->emulation || !cpu->ram || cpu->S >= 0x1ffeu ||
        !((pointer < 0x1fffu && !(cpu->PB & 0x40u)) ||
          (pointer >= 0x8000u && pointer != 0xffffu)) ||
        g_recomp_stack_top <= 0 || g_recomp_stack_top >= kRuntimeRecompStackCapacity ||
        g_dispatch_depth_count >= kDispatchRepeatLimit || g_tailcall_context_valid ||
        g_hle_tail_request_depth || g_cpu_owned_unwind_scope || g_sr_paired_tail_owner ||
        sr_runner_event_enabled(SR_EVENT_MASK_DYNAMIC_DISPATCH | SR_EVENT_MASK_EXECUTION_BLOCK |
            SR_EVENT_MASK_RECOMP_FUNCTION | SR_EVENT_MASK_MEMORY_WRITE | SR_EVENT_MASK_REGISTER_ACCESS))
        return false;
    /* A suspended driver at this exact depth and S must receive the handoff. */
    return !parent || parent->cpu != cpu || parent->entry_stack != cpu->S ||
           parent->activation_depth != g_recomp_stack_top;
#else
    (void)cpu; (void)pointer;
    return false;
#endif
}

/* Enter the already resolved first body through the ordinary recursion,
 * PB and activation boundary. Any subsequent request needs full dispatch.
 * Leave adopted transfers for the driver that owns them. */
NOINLINE RecompReturn sr_dispatch_indexed_first(CpuState *cpu, uint32 target,
        uint32 site, SrNativeContinuationLeaf leaf) {
    SR_CALL_STAT(SR_STAT_DISPATCH_LEAF);
    RecompReturn result = dispatch_enter(cpu, target, leaf, cpu->S, site & 0xffffffu);
    if (result != RECOMP_RETURN_TAILCALL || g_sr_paired_tail_owner != NULL)
        return result;
    return cpu_dispatch_pc_from(cpu, g_tailcall_pc24, g_tailcall_miss_s, g_tailcall_src24);
}

/* The generator checked the live full target against an exact public body.
 * Fold only the hand-up to the current paired driver and its immediate
 * re-entry. With S unchanged this cannot be an indirect return or adoption.
 * Leave other drivers, pending transfers, observers and deep recursion on
 * the original path. A rejected guard never consumes any state. */
#ifdef SNESRECOMP_COMPACT_COLD_ATTRIBUTES
SNESRECOMP_COMPACT_COLD_ATTRIBUTES
#endif
int sr_try_threaded_jump(CpuState *cpu, uint32 entry, uint32 target_mx, uint32 site) {
#if SNESRECOMP_MINIMAL_ACTIVATION_STACK && !SNESRECOMP_SEMANTIC_DISPATCH_TRACE && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER
    const PairedTailDriver *driver = g_sr_paired_tail_driver;
    const uint16 stack = (uint16)entry;
    const uint32 target = target_mx & 0xffffffu;
    const unsigned depth = g_dispatch_depth_count;
    if (driver == NULL || driver->cpu != cpu || driver->entry_stack != stack ||
        (entry >> 16) != 1u || cpu->emulation || cpu->S != stack ||
        cpu->m_flag != ((target_mx >> 24) & 1u) || cpu->x_flag != ((target_mx >> 25) & 1u) ||
        depth == 0 || depth > kDispatchRepeatLimit || g_tailcall_context_valid ||
        g_sr_paired_tail_owner != NULL || g_recomp_stack_top <= 0 ||
        g_recomp_stack_top >= kRuntimeRecompStackCapacity ||
        driver->activation_depth != g_recomp_stack_top - 1 ||
        sr_runner_event_enabled(SR_EVENT_MASK_DYNAMIC_DISPATCH))
        return 0;

    /* Reuse the activation and its inherited entry metadata. The next
     * nested dispatch must see this handler in the recursion guard. */
    sr_tail_request(target, stack, site);
    g_dispatch_depth[depth - 1] = target;
    cpu->PB = (uint8)(target >> 16);
    cpu->host_return_valid = 1;
    return 1;
#else
    (void)cpu; (void)entry; (void)target_mx; (void)site;
    return 0;
#endif
}
#endif

SNESRECOMP_HOT_CODE(sr_dispatch_once_from)
RecompReturn sr_dispatch_once_from(CpuState *cpu, uint32 pc24,
                                  uint16 miss_restore_stack,
                                  uint32 source_pc24) {
    RecompReturn (*function)(CpuState *);
    int mirrored;
    pc24 &= 0xffffffu;
    source_pc24 &= 0xffffffu;
    function = sr_take_dispatch_leaf(cpu, pc24);
    SR_CALL_STAT(function != NULL ? SR_STAT_DISPATCH_LEAF : SR_STAT_DISPATCH_ONCE);
    mirrored = 0;
    if (function == NULL) function = dispatch_lookup_mirrored(cpu, pc24, &mirrored);
    /* A body was found and nobody is listening for dispatches: nothing is left
     * of the general path but running it. */
    if (function != NULL
#if !SNESRECOMP_SEMANTIC_DISPATCH_TRACE
        && !sr_runner_event_enabled(SR_EVENT_MASK_DYNAMIC_DISPATCH)
#endif
        )
        return dispatch_enter(cpu, pc24, function, miss_restore_stack, source_pc24);
    return dispatch_once_general(cpu, pc24, miss_restore_stack, source_pc24, function,
                                 mirrored);
}

static NOINLINE RecompReturn dispatch_once_general(
        CpuState *cpu, uint32 pc24, uint16 miss_restore_stack, uint32 source_pc24,
        RecompReturn (*function)(CpuState *), int mirrored) {
    unsigned index;
#if !SNESRECOMP_SEMANTIC_DISPATCH_TRACE
    record_dispatch(pc24, source_pc24, cpu, function != NULL, mirrored,
                    0, 0, g_last_recomp_func);
#endif
    if (function == NULL &&
        !dispatch_source_is_continuation(cpu, source_pc24)) {
        uint8 opcode = cpu_read8(cpu, (uint8)(pc24 >> 16), (uint16)pc24);
        if (opcode != 0x60u && opcode != 0x6bu) {
            dispatch_missing_body_warn(cpu, source_pc24, pc24);
        }
    }

    if (function == NULL && g_rtl_game_execution != NULL &&
        g_rtl_game_execution->recover_dispatch_miss != NULL &&
        g_rtl_game_execution->recover_dispatch_miss(source_pc24, pc24)) {
        uint8 bank = (uint8)(pc24 >> 16);
        uint16 address = (uint16)pc24;
        uint8 opcode = cpu_read8(cpu, bank, address);
        uint32 followed = 0xffffffffu;
        if (opcode == 0x80u) {
            int8 delta = (int8)cpu_read8(cpu, bank, (uint16)(address + 1u));
            followed = ((uint32)bank << 16) |
                       (uint16)(address + 2u + delta);
        } else if (opcode == 0x82u) {
            int16 delta = (int16)cpu_read16(cpu, bank, (uint16)(address + 1u));
            followed = ((uint32)bank << 16) |
                       (uint16)(address + 3u + delta);
        }
        if (followed != 0xffffffffu) {
            function = dispatch_lookup_mirrored(cpu, followed, &mirrored);
            if (function != NULL) pc24 = followed;
        }
        if (function == NULL) {
            /* The game-approved target is a data-driven handler that has no
             * emitted body. Model its return instead of treating the miss as
             * a return from the surrounding host function: the next word on
             * the 65816 stack is the handler's RTS continuation, and that
             * continuation may contain width-restoring REP/SEP instructions. */
            uint16 return_address =
                (uint16)cpu_read8(cpu, 0u, (uint16)(cpu->S + 1u));
            return_address |=
                (uint16)cpu_read8(cpu, 0u, (uint16)(cpu->S + 2u)) << 8;
            cpu->S = (uint16)(cpu->S + 2u);
            pc24 = ((uint32)bank << 16) |
                   (uint16)(return_address + 1u);
            function = dispatch_lookup_mirrored(cpu, pc24, &mirrored);
        }
    }

    for (index = 0u; function == NULL && index < 8u; ++index) {
        uint8 bank = (uint8)(pc24 >> 16);
        uint8 opcode = cpu_read8(cpu, bank, (uint16)pc24);
        uint16 return_address;
        if (opcode != 0x60u && opcode != 0x6bu) break;
        return_address = (uint16)cpu_read8(cpu, 0u, (uint16)(cpu->S + 1u));
        return_address |= (uint16)cpu_read8(cpu, 0u,
                                            (uint16)(cpu->S + 2u)) << 8;
        cpu->S = (uint16)(cpu->S + 2u);
        if (opcode == 0x6bu) {
            bank = cpu_read8(cpu, 0u, (uint16)(cpu->S + 1u));
            ++cpu->S;
        }
        pc24 = ((uint32)bank << 16) | (uint16)(return_address + 1u);
        function = dispatch_lookup_mirrored(cpu, pc24, &mirrored);
    }

    if (function == NULL) {
        if (sr_runner_event_enabled(SR_EVENT_MASK_ERROR)) {
            sr_runner_emit_error(
                g_snes, SR_RUNNER_ERROR_DISPATCH_MISS,
                SR_EVENT_ERROR_RECOVERABLE, pc24, source_pc24,
                "dispatch-miss");
        }
        cpu->S = miss_restore_stack;
        return RECOMP_RETURN_NORMAL;
    }
    return dispatch_enter(cpu, pc24, function, miss_restore_stack, source_pc24);
}

/* Skip only the registry search for a statically known hardware vector.
 * A changed registry, missing live width, pending native continuation or
 * observer belongs to the original dispatcher. Never cache an overlay
 * pointer across a callback. */
RecompReturn sr_dispatch_vector_row(CpuState *cpu, uint32 vector,
                                    uint16 stack, uint32 source, unsigned row) {
#if SNESRECOMP_COMPACT_SHIPPING && !SNESRECOMP_SEMANTIC_DISPATCH_TRACE && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER
    if (!g_tailcall_context_valid && row < g_dispatch_table_count &&
        g_dispatch_table[row].pc24 == vector &&
        !sr_runner_event_enabled(SR_EVENT_MASK_DYNAMIC_DISPATCH)) {
        unsigned mx = ((cpu->m_flag & 1u) << 1) | (cpu->x_flag & 1u);
        SrCallee fn = sr_dispatch_variant(&g_dispatch_table[row], mx);
        if (fn != NULL) {
            SR_CALL_STAT(SR_STAT_DISPATCH_ONCE);
            RecompReturn result = dispatch_enter(cpu, vector, fn, stack, source & 0xffffffu);
            if (result != RECOMP_RETURN_TAILCALL || g_sr_paired_tail_owner != NULL)
                return result;
            return cpu_dispatch_pc_from(cpu, g_tailcall_pc24, g_tailcall_miss_s, g_tailcall_src24);
        }
    }
#else
    (void)row;
#endif
    return cpu_dispatch_pc_from(cpu, vector, stack, source);
}

SNESRECOMP_HOT_CODE(cpu_dispatch_pc_from)
RecompReturn cpu_dispatch_pc_from(CpuState *cpu, uint32 pc24,
                                  uint16 miss_restore_stack,
                                  uint32 source_pc24) {
    for (;;) {
        RecompReturn result = sr_dispatch_once_from(cpu, pc24, miss_restore_stack,
                                            source_pc24);
        /* A pending adopted transfer belongs to an outer paired-tail driver. */
        if (result != RECOMP_RETURN_TAILCALL || g_sr_paired_tail_owner != NULL)
            return result;
        pc24 = g_tailcall_pc24;
        miss_restore_stack = g_tailcall_miss_s;
        source_pc24 = g_tailcall_src24;
    }
}

RecompReturn cpu_dispatch_pc(CpuState *cpu, uint32 pc24,
                             uint16 miss_restore_stack) {
    return cpu_dispatch_pc_from(cpu, pc24, miss_restore_stack, 0xffffffu);
}

SrNativeContinuationLeaf sr_lookup_indirect_dispatch(CpuState *cpu, uint32 pc24) {
    int mirrored;
    return dispatch_lookup_mirrored(cpu, pc24 & 0xffffffu, &mirrored);
}

SNESRECOMP_HOT_CODE(cpu_dispatch_has_entry)
int cpu_dispatch_has_entry(CpuState *cpu, uint32 pc24) {
    int mirrored;
    return dispatch_lookup_mirrored(cpu, pc24 & 0xffffffu, &mirrored) != NULL;
}
