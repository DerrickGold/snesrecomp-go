#ifndef SNESRECOMP_CART_H
#define SNESRECOMP_CART_H

#include "cart_map.h"
#include "snesrecomp/runtime_config.h"
#if SNESRECOMP_SUPERFX
#include "snesrecomp/gsu.h"
#endif

#include <stddef.h>
#include <stdint.h>
#include <stdbool.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct Snes Snes;
typedef struct Cart Cart;
typedef struct SaveLoadInfo SaveLoadInfo;

/* Public layout retained for generated/runtime ABI compatibility. */
struct Cart {
    Snes *snes;
    uint8_t type;
    uint8_t *rom;
    uint32_t romSize;
    uint8_t *ram;
    uint32_t ramSize;
    /* Appended: the board's coprocessor (SrCartChip) and its device. */
    uint8_t chip;
    struct Dsp1 *dsp1;
    /* Set with dsp1, NULL without: see Dsp1Ops in dsp1.h. */
    const struct Dsp1Ops *dsp1_ops;
#if SNESRECOMP_SUPERFX
    SrGsu *gsu;  /* Borrowed, including its shared work RAM. */
#endif
};

typedef enum SrCartChip {
    SR_CART_CHIP_NONE = 0,
    /* HiROM or small LoROM. The board selects the port addresses. */
    SR_CART_CHIP_DSP1 = 1,
    SR_CART_CHIP_SUPERFX = 2
} SrCartChip;

Cart *cart_init(Snes *snes);
void cart_free(Cart *cart);
void cart_reset(Cart *cart);
void cart_load(Cart *cart, int type, uint8_t *rom, int rom_size, int ram_size);
#if SNESRECOMP_ROM_PAGING
bool cart_load_paged(Cart *cart, int type, int rom_size, int ram_size);
#endif
uint8_t cart_read(Cart *cart, uint8_t bank, uint16_t address);
void cart_write(Cart *cart, uint8_t bank, uint16_t address, uint8_t value);
void cart_saveload(Cart *cart, SaveLoadInfo *info);
/* Larger LoROM boards wire the DSP to a different bank range. */
static inline bool cart_supports_dsp1(const Cart *cart) {
    return cart->type == SR_CART_MAPPING_HIROM ||
           (cart->type == SR_CART_MAPPING_LOROM && cart->romSize &&
            cart->romSize <= 0x100000u);
}

/* The register select is A12 on HiROM and A14 on small LoROM. */
static inline unsigned cart_dsp1_select(const Cart *cart) {
    return cart->type == SR_CART_MAPPING_HIROM ? 0x1000u : 0x4000u;
}

#if SNESRECOMP_SUPERFX
/* Device-side physical ROM read. The CPU's access grants do not apply. */
uint8_t cart_read_rom_at(void *ctx, uint32_t offset);
#endif

/* The Super FX board has both half-bank and linear ROM windows. Keep this
 * decode shared by byte transfers and ROM shortcuts, including the pager. */
static inline SrCartMapping cart_bank_mapping(const Cart *cart, uint8_t bank) {
#if SNESRECOMP_SUPERFX
    if (cart->chip == SR_CART_CHIP_SUPERFX) {
        bank &= 0x7fu;
        if (bank >= 0x60u) return SR_CART_MAPPING_NONE;
        if (bank >= 0x40u) return SR_CART_MAPPING_HIROM;
    }
#else
    (void)bank;
#endif
    return (SrCartMapping)cart->type;
}

/* Chip select takes precedence over SRAM on HiROM and ROM mirrors
 * on small LoROM. Keep this decode shared with direct CPU and DMA paths. */
static inline bool cart_chip_window(const Cart *cart, uint8_t bank,
                                    uint16_t address) {
#if SNESRECOMP_SUPERFX
    if (cart->chip == SR_CART_CHIP_SUPERFX) {
        if (sr_gsu_maps(bank, address)) return true;
        return ((bank & 0x7fu) < 0x40u ? address >= 0x8000u : (bank & 0x7fu) < 0x60u) &&
               cart->gsu && sr_gsu_rom_owned(cart->gsu);
    }
#endif
    if (cart->chip != SR_CART_CHIP_DSP1) return false;
    if (cart->type == SR_CART_MAPPING_HIROM)
        return (bank & 0x7fu) < 0x20u && address >= 0x6000u && address < 0x8000u;
    return cart_supports_dsp1(cart) && (bank & 0x60u) == 0x20u && address >= 0x8000u;
}
/* Declares the board's coprocessor after a load. A DSP-1 board with no
 * firmware attached reads zero from the chip's window and reports it once. */
void cart_set_chip(Cart *cart, SrCartChip chip);
/* Gives a DSP-1 board its program: the player's 8192-byte firmware image in
 * either byte order. Marks the board as DSP-1. Returns false for a board the
 * runtime does not map or an image that does not run. */
bool cart_attach_dsp1(Cart *cart, const uint8_t *firmware,
                      size_t firmware_byte_size);
/* The same with a device the caller created. The cart owns it afterwards,
 * and frees it when the board is refused. */
/* Gives a DSP-1 board a program translated ahead of time, so it needs no
 * firmware at run time. With the image it was translated from as well, the
 * interpreter runs beside it and checks it on every access. */
struct SrDsp1Program;
bool cart_attach_dsp1_program(Cart *cart, const struct SrDsp1Program *program,
                              const uint8_t *check_firmware,
                              size_t firmware_byte_size);
bool cart_attach_dsp1_device(Cart *cart, struct Dsp1 *dsp);

#ifdef __cplusplus
}
#endif

#endif
