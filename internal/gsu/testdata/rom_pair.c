/* A synthetic cartridge with different bytes in adjacent banks and pages.
 * The byte callbacks also verify R14, the intermediate GETB and the latch
 * at both read sites. No pointer into the pager survives another read. */
#include "cart_rom.h"
#include <assert.h>
#include <string.h>

static uint8_t image[131072], ram[32768];
static unsigned bytes, words, copied;
static bool streaming;
static uint16_t start, expected_flags[2], expected_registers[2][15];
static bool recording;
static SrGsu *current;
static Cart cart;

void cart_set_chip(Cart *c, SrCartChip chip) { c->chip = chip; }
uint8_t cart_read_rom_at(void *ctx, uint32_t off) { return cart_rom_checked_byte(ctx, off); }

static uint32_t physical(uint16_t addr) {
    uint32_t bank = current->rombr, width = bank < 0x40 ? 32768u : 65536u;
    return (bank * width + addr % width) % sizeof image;
}

/* The scalar reads expose the intermediate GETB/GETBH, the old S/Z
 * observed by INC/DEC and the fresh arithmetic flags from ADD. Only
 * the fetch PC and selectors can be deferred within these regions. */
static void check_state(unsigned which) {
    uint16_t flags = current->sfr & (SR_GSU_S | SR_GSU_Z | SR_GSU_C | SR_GSU_V);
    size_t size = sizeof expected_registers[which];
    if (recording) {
        expected_flags[which] = flags;
        memcpy(expected_registers[which], current->r, size);
    } else {
        assert(expected_flags[which] == flags);
        assert(!memcmp(expected_registers[which], current->r, size));
    }
    assert(current->romdr == (which ? image[physical(start)] : 0x7a));
}

static uint8_t observe(void *ctx, uint32_t off) {
    assert(ctx == &cart && bytes < 2 && !words);
    check_state(bytes);
    assert(current->r[14] == (uint16_t)(start + bytes));
    assert(physical(current->r[14]) == off);
    ++bytes;
    return image[off];
}
#if SNESRECOMP_ROM_PAGING
void sr_platform_rom_copy(uint32_t off, void *dest, size_t n) {
    assert(streaming && off < sizeof image && n <= sizeof image - off);
    memcpy(dest, image + off, n);
    copied += n;
}
uint8_t sr_platform_rom_read8(uint32_t off) {
    if (streaming) { ++bytes; return image[off]; }
    return observe(&cart, off);
}
#if SNESRECOMP_ROM_WORD_ACCESS
uint16_t sr_platform_rom_read16(uint32_t off) {
    if (streaming) {
        ++words;
        return image[off] | ((uint16_t)image[off+1] << 8);
    }
    assert(off == physical(start) && off+1 == physical(start+1));
    assert(!bytes && !words && current->r[14] == start);
    check_state(0);
    ++words;
    return image[off] | ((uint16_t)image[off+1] << 8);
}
#endif
#endif
#if SNESRECOMP_ROM_SHADOW
uint8_t sr_platform_rom_shadow_read8(uint32_t off, uint8_t value) {
    assert(value == image[off]);
    if (streaming) { ++bytes; return value; }
    return observe(&cart, off);
}
#endif

static void check(unsigned pc, unsigned count, unsigned bank, uint16_t addr, SrGsuRomRead reader) {
    SrGsu s;
    assert(sr_gsu_init(&s, &g_sr_gsu_program, ram, sizeof ram, reader, &cart));
    s.pc = pc;
    s.r[15] = pc + 1;
    s.sfr = SR_GSU_GO | SR_GSU_C | SR_GSU_Z | SR_GSU_V;
    s.scmr = SR_GSU_RAN | SR_GSU_RON;
    s.rombr = bank;
    start = addr;
    s.r[0] = addr - 1;
    s.r[1] = 1; /* ADD wraps through zero and can overflow. */
    s.r[6] = 0xd00d;
    switch (pc) {
    case 0x8160:
    case 0x81c0:
    case 0x8200:
    case 0x8060:
    case 0x80a0: s.r[14] = addr - 1; break;
    case 0x81a0:
    case 0x8080: s.r[14] = addr + 1; break;
    case 0x81e0:
        s.sfr |= SR_GSU_WITH;
        s.src = s.dst = 6;
        s.r[6] = addr;
        break;
    case 0x80e0: s.r[0] = addr | 0x8100; break;
    case 0x8100: s.r[0] = (addr << 8) | 0x80; break;
    case 0x8120:
        /* Shift in the low bit of the requested address and shift
         * out its complement. The first latch still sees the old C. */
        if (!(addr & 1)) s.sfr &= ~SR_GSU_C;
        s.r[0] = (addr >> 1) | ((addr & 1) ? 0 : 0x8000);
        break;
    }
    s.romdr = 0x7a;
    SrGsu scalar = s;
    current = &scalar;
    recording = true;
    bytes = words = 0;
    for (unsigned j = 0; j < count; ++j) assert(sr_gsu_step(&scalar, 1) == 1);
    assert(!scalar.fault && scalar.r[14] == (uint16_t)(start + 1));
    assert(scalar.romdr == image[physical(start+1)]);
    if (pc >= 0x8160) {
        unsigned dst = pc == 0x81c0 ? 0 : 6;
        unsigned low = dst == 0 ? 0x7a : s.r[6] & 255u;
        unsigned first = low | ((uint16_t)image[physical(start)] << 8);
        if (bytes) assert(expected_registers[1][dst] == first);
        assert(scalar.r[dst] == (pc == 0x8200 ? low | ((uint16_t)scalar.romdr << 8) : first));
    }
    assert(!words);
    assert((reader == observe || SNESRECOMP_ROM_SHADOW || SNESRECOMP_ROM_PAGING) ? bytes == 2 : !bytes);
    recording = false;
    for (unsigned split = 0; split <= count; ++split) {
        SrGsu combined = s;
        current = &combined;
        bytes = words = 0;
        assert(sr_gsu_step(&combined, split) == split);
        assert(sr_gsu_step(&combined, count-split) == count-split);
        assert(!memcmp(&combined, &scalar, sizeof scalar));
#if SNESRECOMP_ROM_PAGING && SNESRECOMP_ROM_WORD_ACCESS
        if (reader == cart_read_rom_at && (!split || split == count)) {
            bool pair = pc != 0x8120 && pc != 0x8140 && pc != 0x81e0 && (start & 32767u) != 32767u;
            assert(words == (unsigned)pair);
        }
#endif
        if (reader == observe || SNESRECOMP_ROM_SHADOW || SNESRECOMP_ROM_PAGING)
            assert(words * 2 + bytes == 2);
    }
    current = NULL;
}
/* The same program can execute as byte reads, word pairs, or a complete
 * stream. A refusal must leave all state intact for the next choice. */
static void check_stream(unsigned bank, uint16_t addr) {
    streaming = true;
    SrGsu g;
    assert(sr_gsu_init(&g, &g_sr_gsu_program, ram, sizeof ram, cart_read_rom_at, &cart));
    g.sfr = SR_GSU_GO;
    g.scmr = SR_GSU_RAN | SR_GSU_RON;
    g.rombr = bank;
    g.r[1] = 0x7ffd;
    g.r[12] = 6;
    g.pc = g.r[13] = 0x8222;
    g.r[14] = addr;
    g.r[15] = g.pc + 1;
    g.romdr = 0x7a;
    SrGsu scalar = g;
    uint8_t expected[sizeof ram];
    bytes = words = copied = 0;
    memset(ram, 0xa5, sizeof ram);
    for (unsigned i = 0; i < 54; ++i) assert(sr_gsu_step(&scalar, 1) == 1);
    memcpy(expected, ram, sizeof ram);
    memset(ram, 0xa5, sizeof ram);
    bytes = words = copied = 0;
    assert(sr_gsu_step(&g, 54) == 54);
    assert(!memcmp(&scalar, &g, sizeof g) && !memcmp(expected, ram, sizeof ram));
    if (SNESRECOMP_ROM_PAGING || SNESRECOMP_ROM_SHADOW)
        assert(bytes + 2 * words + copied == 12);
    if (SNESRECOMP_ROM_PAGING && addr == 0x1fff)
        assert(copied == 12);
    streaming = false;
}

int main(void) {
    const uint16_t addresses[] = {0, 1, 0x7f, 0x80, 0x1fff, 0x7ffe, 0x7fff, 0x8000, 0xfffe, 0xffff};
    for (unsigned i=0; i<sizeof image; i++) image[i] = (uint8_t)((i * 57u) ^ (i >> 13));
    cart.romSize = sizeof image;
    cart.rom = SNESRECOMP_ROM_PAGING ? NULL : image;
    for (unsigned bank=0; bank<0x60; bank++) {
        for (unsigned i=0; i<sizeof addresses/sizeof *addresses; i++) {
            check_stream(bank, addresses[i]);
            for (unsigned custom=0; custom<2; custom++) {
                SrGsuRomRead reader = custom ? observe : cart_read_rom_at;
                check(0x8000, 8, bank, addresses[i], reader);
                check(0x8020, 5, bank, addresses[i], reader);
                check(0x8040, 9, bank, addresses[i], reader);
                check(0x8060, 4, bank, addresses[i], reader);
                check(0x8080, 4, bank, addresses[i], reader);
                check(0x80a0, 6, bank, addresses[i], reader);
                check(0x80c0, 6, bank, addresses[i], reader);
                check(0x80e0, 5, bank, addresses[i] & 255, reader);
                check(0x8100, 5, bank, addresses[i] & 255, reader);
                check(0x8120, 5, bank, addresses[i], reader);
                check(0x8140, 6, bank, addresses[i], reader);
                check(0x8160, 5, bank, addresses[i], reader);
                check(0x8180, 6, bank, addresses[i], reader);
                check(0x81a0, 6, bank, addresses[i], reader);
                check(0x81c0, 5, bank, addresses[i], reader);
                check(0x81e0, 6, bank, addresses[i], reader);
                check(0x8200, 8, bank, addresses[i], reader);
            }
        }
    }
    return 0;
}
