#pragma once

#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/runtime.h"
// Shared by promoted transfers and the bus tests for each pager mode.
static inline uint32 sr_promoted_pointer_word(CpuState *cpu, uint32 bank, uint32 address) {
#if SNESRECOMP_ROM_PAGING && SNESRECOMP_ROM_PEEK && !SNESRECOMP_ROM_SHADOW
    /* A full HiROM bank can put an indexed jump table in its lower
     * half. Try the live word once before doing two separate reads. */
    if (bank >= 0xc00000u && address < 0x8000u) {
        uint8 word[2];
        if (sr_bus_peek_rom_span(bank | address, word, 2u))
            return word[0] | (uint32)word[1] << 8;
    }
#endif
    return cpu_read16_bank_wrap(cpu, (uint8)(bank >> 16), (uint16)address);
}
