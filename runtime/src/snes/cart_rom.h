#pragma once

#include "cart.h"
#if SNESRECOMP_ROM_SHADOW || SNESRECOMP_ROM_PAGING
#include "snesrecomp/platform_hooks.h"
#endif

/* Physical storage access shared by the CPU mapper and coprocessors.
 * Let the pager resolve each read. A CPU or DMA access can evict a slot
 * or change a previously latched byte between calls. */
static inline uint8_t cart_rom_byte(const Cart *cart, uint32_t offset) {
#if SNESRECOMP_ROM_PAGING
    if (!cart->rom) return sr_platform_rom_read8(offset);
#endif
#if SNESRECOMP_ROM_SHADOW
    return sr_platform_rom_shadow_read8(offset, cart->rom[offset]);
#else
    return cart->rom[offset];
#endif
}

static inline uint8_t cart_rom_checked_byte(const Cart *cart, uint32_t offset) {
    if (!cart || offset >= cart->romSize) return 0u;
#if !SNESRECOMP_ROM_PAGING
    if (!cart->rom) return 0u;
#endif
    return cart_rom_byte(cart, offset);
}
