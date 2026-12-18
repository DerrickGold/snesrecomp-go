#include "rom.h"

#include "snes.h"
#include "cart.h"

#include <limits.h>
#include <stdio.h>

bool snes_loadRom(Snes *snes, const uint8_t *data, int length) {
    if (snes == NULL || snes->cart == NULL || data == NULL || length < 0) {
        return false;
    }

    SrRomImage image;
    const SrRomStatus status = sr_rom_prepare(data, (size_t)length, &image);
    if (status != SR_ROM_OK) {
        fprintf(stderr, "Failed to load ROM: %s\n", sr_rom_status_string(status));
        return false;
    }

    cart_load(snes->cart, (int)image.info.mapping, image.data,
              (int)image.size, (int)image.info.ram_size);
    const bool loaded = snes->cart->rom != NULL &&
                        snes->cart->romSize == (uint32_t)image.size;
    /* The DSP flag covers multiple NEC chips. A slow LoROM board of
     * type $03 is the small DSP-1 layout. Fast $03 is a DSP-4. */
    if (loaded && image.info.dsp && cart_supports_dsp1(snes->cart) &&
        (image.info.mapping == SR_CART_MAPPING_HIROM ||
         (image.data[0x7fd5u] == 0x20u && image.data[0x7fd6u] == 0x03u)))
        cart_set_chip(snes->cart, SR_CART_CHIP_DSP1);
#if SNESRECOMP_SUPERFX
    if (loaded && image.info.superfx)
        cart_set_chip(snes->cart, SR_CART_CHIP_SUPERFX);
#endif
    sr_rom_release(&image);
    return loaded;
}
