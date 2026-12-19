/* A synthetic type-$13 cartridge. Deliberately give plain LoROM aliases
 * and shared work RAM different contents. Exercise resident, paged and
 * shadowed ROM on the CPU, GSU, DMA and HDMA paths without game assets. */
#include "runner_hdma_internal.h"
#include "runner_state_internal.h"
#include "snes/saveload.h"
#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/runtime.h"
#include "snesrecomp/gsu.h"
#include <stdio.h>
#include <stdlib.h>

/* Inspect the actual private grant decision as well as the final pixels.
 * A test that only checks VRAM can pass with every transfer falling back. */
#include "../src/snes/dma.c"

void RtlApuLock(void) {}
void RtlApuUnlock(void) {}
const DispatchEntry g_dispatch_table[] = {{0}};
const unsigned g_dispatch_table_count = 0;

#define CHECK(x) do { if (!(x)) { \
    fprintf(stderr, "GSU bus, line %d: %s\n", __LINE__, #x); exit(1); \
} } while (0)

static uint8_t image[0x100000], ram[0x20000];
static SrGsu device;
static unsigned rom_reads;

#if SNESRECOMP_ROM_SHADOW
uint8_t sr_platform_rom_shadow_read8(uint32_t offset, uint8_t resident) {
    CHECK(offset < sizeof image);
    ++rom_reads;
    return resident;
}
void sr_platform_rom_shadow_check_span(uint32_t offset, uint32_t length) {
    CHECK(offset <= sizeof image && length <= sizeof image - offset);
    ++rom_reads;
}
#endif

#if SNESRECOMP_ROM_PAGING
static uint8_t *paged = image;
static uint32_t paged_size = sizeof image, last_read;
static unsigned word_reads;

uint8_t sr_platform_rom_read8(uint32_t offset) {
    CHECK(offset < paged_size);
    ++rom_reads;
    last_read = offset;
    return paged[offset];
}
#if SNESRECOMP_ROM_WORD_ACCESS
uint16_t sr_platform_rom_read16(uint32_t offset) {
    CHECK(offset < paged_size - 1u);
    ++rom_reads;
    ++word_reads;
    last_read = offset;
    return paged[offset] | ((uint16_t)paged[offset + 1u] << 8);
}
#endif
void sr_platform_rom_copy(uint32_t offset, void *dest, size_t size) {
    CHECK(offset <= paged_size && size <= paged_size - offset);
    ++rom_reads;
    last_read = offset;
    memcpy(dest, paged + offset, size);
}
#if SNESRECOMP_ROM_PEEK
/* Only bytes below this boundary are resident. A missing suffix must
 * decline without falling through to the ordinary page-loading copy. */
static uint32_t resident_end = UINT32_MAX;
bool sr_platform_rom_peek(uint32_t offset, void *dest, size_t size) {
    CHECK(offset <= paged_size && size <= paged_size - offset);
    if (offset > resident_end || size > resident_end - offset) return false;
    memcpy(dest, paged + offset, size);
    return true;
}
#endif
bool sr_platform_rom_patch(uint32_t offset, const void *src, size_t size) {
    CHECK(paged != image && offset <= paged_size && size <= paged_size - offset);
    memcpy(paged + offset, src, size);
    return true;
}
#endif

static unsigned stop_program(SrGsu *g, unsigned budget) {
    CHECK(budget && g->pc == 0x01b301u);
    sr_gsu_stop(g);
    return 1u;
}

static void setup(void) {
    static const SrGsuProgram program = {
        .abi = SR_GSU_ABI, .rom_size = sizeof image, .run = stop_program,
        .image_sha256 = "0000000000000000000000000000000000000000000000000000000000000000"
    };
    image[0] = 0x78;
    image[0x7fd5] = 0x20;
    image[0x7fd6] = 0x13;
    image[0x7fd7] = 10;
    image[0x7fde] = image[0x7fdf] = 0xff;
    image[0x7ffd] = 0x80;
    image[0x10000] = 0xc8;
    image[0x18000] = 0x45;
    image[0x18001] = 0x67;
    memset(image + 0x80000, 0xa9, 0x8000);
    cpu_state_init(&g_cpu, g_ram);
    g_snes = snes_init(g_ram);
    CHECK(g_snes && snes_loadRom(g_snes, image, sizeof image));
    g_ppu = g_snes->ppu;
    g_dma = g_snes->dma;
    Cart *cart = g_snes->cart;
    CHECK(cart->chip == SR_CART_CHIP_SUPERFX && !cart->ramSize && !cart->gsu);
    CHECK(!cart_read(cart, 0x70, 0x2c00));
#if SNESRECOMP_ROM_PAGING
    CHECK(cart_load_paged(cart, SR_CART_MAPPING_LOROM, sizeof image, 0));
    CHECK(cart->chip == SR_CART_CHIP_NONE);
#endif
    g_rom = cart->rom;
    CHECK(sr_gsu_init(&device, &program, ram, sizeof ram, cart_read_rom_at, cart));
    CHECK(sr_gsu_attach(cart, &device));
    CHECK(cart->chip == SR_CART_CHIP_SUPERFX && cart->gsu == &device);
}

static uint8_t mapped_read(void *context, uint32_t offset) {
    unsigned *reads = context;
    CHECK(offset == 0x18000);
    return (uint8_t)(0xc0 + ++*reads);
}

static void check_rom_latch(void) {
    Cart *cart = g_snes->cart;
    SrGsu g = device;
    unsigned before = rom_reads;
    g.rombr = 3;
    g.r[14] = 0x8000;
    sr_gsu_latch_rom(&g);
    CHECK(g.romdr == 0x45);
    g.r[14] = 1; /* Mirrored half of the same LoROM bank. */
    sr_gsu_latch_rom(&g);
    CHECK(g.romdr == 0x67);
    g.rombr = 0x51; /* Linear map, wrapping at the physical ROM size. */
    g.r[14] = 0x8000;
    sr_gsu_latch_rom(&g);
    CHECK(g.romdr == 0x45);

    /* An intervening read may have displaced a pager slot. Even a
     * repeated latch must observe the latest byte and storage hook. */
    CHECK(cart_read_rom_at(cart, 0x10000) == 0xc8);
    uint8_t *storage = cart->rom ? cart->rom : image;
    storage[0x18000] = 0x92;
    sr_gsu_latch_rom(&g);
    CHECK(g.romdr == 0x92);
    storage[0x18000] = 0x45;
#if SNESRECOMP_ROM_PAGING || SNESRECOMP_ROM_SHADOW
    CHECK(rom_reads == before + 5);
#else
    CHECK(rom_reads == before);
#endif
    before = rom_reads;
    Cart short_cart = *cart;
    short_cart.romSize = 0x18000;
    g.context = &short_cart;
    sr_gsu_latch_rom(&g);
    CHECK(!g.romdr && !g.fault);
    g.context = NULL;
    sr_gsu_latch_rom(&g);
    CHECK(!g.romdr && !g.fault);

    /* Attachment and reset must preserve a custom address mapping,
     * including side effects of repeated reads at the same address. */
    unsigned reads = 0;
    CHECK(sr_gsu_init(&g, device.program, ram, sizeof ram, mapped_read, &reads));
    CHECK(sr_gsu_attach(cart, &g));
    sr_gsu_reset(&g);
    g.rombr = 0x41;
    g.r[14] = 0x8000;
    sr_gsu_latch_rom(&g);
    CHECK(g.romdr == 0xc1);
    sr_gsu_latch_rom(&g);
    CHECK(g.romdr == 0xc2);
    g.rombr = 0x60;
    g.pc = 0x12567;
    sr_gsu_latch_rom(&g);
    CHECK(g.fault == SR_GSU_BAD_BANK && g.fault_pc == g.pc);
    CHECK(g.romdr == 0xc2 && reads == 2 && rom_reads == before);

    /* The RAM watch sees CPU stores at or after its offset, through both
     * windows, and survives a reset. It is off by default. */
    sr_gsu_reset(&g);
    const uint8_t kept[2] = {ram[0x2bff], ram[0x2c00]};
    cart_write(cart, 0x70, 0x2c00, 0x11);
    CHECK(!g.ram_stored && ram[0x2c00] == 0x11);
    g.ram_watch = 0x2c00;
    cart_write(cart, 0x70, 0x2bff, 0x22);
    cart_write(cart, 0x00, 0x7fff, ram[0x1fff]);
    CHECK(!g.ram_stored && ram[0x2bff] == 0x22);
    cart_write(cart, 0x70, 0x2c00, 0x33);
    CHECK(g.ram_stored && ram[0x2c00] == 0x33);
    sr_gsu_reset(&g);
    CHECK(g.ram_stored && g.ram_watch == 0x2c00);
    ram[0x2bff] = kept[0];
    ram[0x2c00] = kept[1];
    CHECK(sr_gsu_attach(cart, &device));
}

static void check_peek(const SrGsu *g, const uint8_t *expected) {
    SrGsu saved;
    memcpy(&saved, g, sizeof saved);
    unsigned before = rom_reads;
    uint8_t scratch[8];
    memset(scratch, 0x5a, sizeof scratch);
#if SNESRECOMP_ROM_SHADOW || (SNESRECOMP_ROM_PAGING && !SNESRECOMP_ROM_PEEK)
    expected = NULL;
#endif
    CHECK(sr_gsu_peek_rom_stream(g, scratch, sizeof scratch) == (expected != NULL));
    CHECK(rom_reads == before && !memcmp(g, &saved, sizeof saved));
    for (unsigned i = 0; i < sizeof scratch; ++i)
        CHECK(scratch[i] == (expected ? expected[i] : 0x5a));
}

static void reject_stream(const SrGsu *g, uint8_t *dest, unsigned count) {
    CHECK(!sr_gsu_linear_rom_stream(g, dest, count));
    CHECK(!sr_gsu_peek_rom_stream(g, dest, count));
}

static void check_rom_stream(void) {
    SrGsu g = device;
    g.sfr = SR_GSU_GO;
    g.scmr = SR_GSU_RON | SR_GSU_RAN;
    g.rombr = 3;
    g.r[14] = 0x8000;
    g.romdr = 0xaa;
    Cart *cart = g.context;
    uint8_t *storage = cart->rom ? cart->rom : image;
    uint8_t out[8];
    unsigned before = rom_reads;
    /* The low address of this transfer crosses a 4 KiB cache page. */
    for (unsigned i = 0; i < sizeof out; ++i) storage[0x18ffdu+i] = (uint8_t)(i+4u);
    for (unsigned bank = 0; bank < 2; ++bank) {
        g.rombr = bank ? 0x41 : 3;
        g.r[14] = 0x8ffc;
        check_peek(&g, storage + 0x18ffd);
#if SNESRECOMP_ROM_PAGING && SNESRECOMP_ROM_PEEK
        resident_end = 0x19000;
        check_peek(&g, NULL);
        /* Committed streams can still fetch the missing page. */
#endif
        SrGsu saved;
        memcpy(&saved, &g, sizeof saved);
        memset(out, 0xaa, sizeof out);
#if SNESRECOMP_ROM_SHADOW
        reject_stream(&g, out, sizeof out);
        for (unsigned i = 0; i < sizeof out; ++i) CHECK(out[i] == 0xaa);
#else
        CHECK(sr_gsu_linear_rom_stream(&g, out, sizeof out));
        for (unsigned i = 0; i < sizeof out; ++i) CHECK(out[i] == i+4u);
#endif
        CHECK(!memcmp(&saved, &g, sizeof g));
#if SNESRECOMP_ROM_PAGING && SNESRECOMP_ROM_PEEK
        resident_end = UINT32_MAX;
#endif
    }
#if SNESRECOMP_ROM_PAGING
    CHECK(rom_reads == before+2); /* one bulk transfer for each stream */
#else
    CHECK(rom_reads == before);
#endif
    before = rom_reads;
    memset(out, 0xcc, sizeof out);
    reject_stream(&g, out, 0);
    reject_stream(&g, NULL, 1);
    g.r[14] = 0xfffc;
    reject_stream(&g, out, 4);
    g.rombr = 3;
    g.r[14] = 0x7fff;
    reject_stream(&g, out, 1);
    g.r[14] = 0x8000;
    reject_stream(&g, out, ~0u);
    g.rombr = 0x60;
    reject_stream(&g, out, 2);
    g.rombr = 3;
    g.scmr = SR_GSU_RAN;
    reject_stream(&g, out, 2);
    g.scmr = SR_GSU_RON;
    reject_stream(&g, out, 2);
    g.scmr = SR_GSU_RON | SR_GSU_RAN;
    g.sfr = 0;
    reject_stream(&g, out, 2);
    g.sfr = SR_GSU_GO;
    g.fault = SR_GSU_BAD_BANK;
    reject_stream(&g, out, 2);
    g.fault = 0;
    CHECK(!sr_gsu_peek_rom_stream(&g, g.ram + 1, 2));
    CHECK(!sr_gsu_peek_rom_stream(&g, &g.romdr, 1));
    if (cart->rom) CHECK(!sr_gsu_peek_rom_stream(&g, cart->rom + 0x18001, 2));
    Cart bad = *cart;
    g.context = &bad;
    bad.romSize -= 1;
    reject_stream(&g, out, 2);
    bad = *cart;
    bad.rom = storage;
    g.ram = storage + 0x18002;
    reject_stream(&g, out, 2);
    g.ram = ram;
    unsigned reads = 0;
    g.read = mapped_read;
    g.context = &reads;
    reject_stream(&g, out, 2);
    CHECK(reads == 0 && rom_reads == before);
    for (unsigned i = 0; i < sizeof out; ++i) CHECK(out[i] == 0xcc);
    memset(storage + 0x18ffd, 0, sizeof out);
}

/* A failed offer must leave the original reader usable. */
static void decline_mapping(SrGsu *g, Cart *cart, SrGsuPagedRom *map) {
    SrGsuRomRead read = g->read;
    void *context = g->context;
    unsigned before = rom_reads;
    CHECK(!sr_gsu_bind_paged(g, cart, map));
    CHECK(g->read == read && g->context == context && rom_reads == before);
}

#if SNESRECOMP_ROM_PAGING && !SNESRECOMP_ROM_SHADOW
/* Count 32 KiB pages independently of the runtime's address arithmetic.
 * The first 64 banks mirror their halves. Each linear bank uses two pages. */
static unsigned physical_byte(unsigned bank, uint16_t address) {
    unsigned page = bank < 64 ? bank : 2u * (bank - 64u) + address / 32768u;
    return (page * 32768u + address % 32768u) % paged_size;
}

static void check_mapped_address(SrGsu *g, unsigned bank, uint16_t addr) {
    const unsigned lo = physical_byte(bank, addr), hi = physical_byte(bank, addr + 1u);
    g->rombr = (uint8_t)bank;
    g->r[14] = addr;
    g->sfr = SR_GSU_GO | SR_GSU_C | SR_GSU_Z;
    g->scmr = SR_GSU_RON | SR_GSU_RAN;
    unsigned before = rom_reads;
    sr_gsu_latch_rom(g);
    CHECK(!g->fault && g->romdr == paged[lo] && g->r[14] == addr);
    CHECK(rom_reads == before + 1 && last_read == lo);

    /* Streams start *after* the latch. Decline a discontinuity even if
     * the first increment wraps. A refusal may not touch private scratch. */
    uint8_t out[8];
    memset(out, 0x5a, sizeof out);
    bool linear = true;
    for (unsigned i = 1; i <= sizeof out; ++i)
        if (physical_byte(bank, addr + i) != lo + i) linear = false;
    SrGsu saved;
    memcpy(&saved, g, sizeof saved);
    before = rom_reads;
    check_peek(g, linear ? paged + lo + 1 : NULL);
    CHECK(sr_gsu_linear_rom_stream(g, out, sizeof out) == linear);
    CHECK(memcmp(g, &saved, sizeof saved) == 0);
    CHECK(rom_reads == before + linear);
    for (unsigned i = 0; i < sizeof out; ++i)
        CHECK(out[i] == (linear ? paged[lo + 1u + i] : 0x5a));

    /* A pair at a physical wrap or LoROM mirror must fetch two bytes.
     * A 4 KiB page split alone is safe for the word hook. */
    for (unsigned merge = 0; merge < 2; ++merge) {
        g->r[14] = addr;
        g->r[6] = 0x5ac3;
        g->sfr = SR_GSU_GO | SR_GSU_C | SR_GSU_Z;
        unsigned flags = SR_GSU_PAIR_FIRST_INC_DEC | SR_GSU_PAIR_FINAL_SZ;
        if (merge) flags |= SR_GSU_PAIR_MERGE_HIGH;
        unsigned words = word_reads;
        before = rom_reads;
        g->r[6] = sr_gsu_linear_rom_pair(g, 6, flags);
        CHECK(g->r[6] == (merge ? 0xc3 | (paged[lo] << 8) : paged[lo] | (paged[hi] << 8)));
        CHECK(g->r[14] == (uint16_t)(addr + 1u) && g->romdr == paged[hi] && !g->fault);
        unsigned sz = !g->r[14] ? SR_GSU_Z : (g->r[14] & 0x8000u) ? SR_GSU_S : 0;
        CHECK(g->sfr == (SR_GSU_GO | SR_GSU_C | sz));
        if (hi != lo + 1u || !SNESRECOMP_ROM_WORD_ACCESS) CHECK(word_reads == words);
        else if ((addr & 0x7fffu) != 0x7fffu) CHECK(word_reads == words + 1);
        CHECK(rom_reads == before + (word_reads == words ? 2u : 1u));
    }
}

static void check_paged_mapping(void) {
    static const uint16_t addresses[] = {
        0, 1, 0xffc, 0xfff, 0x1000, 0x7ff7, 0x7ff8, 0x7ffe, 0x7fff,
        0x8000, 0x8fff, 0xfff7, 0xfff8, 0xfffe, 0xffff
    };
    paged = malloc(0x200000);
    CHECK(paged);
    for (unsigned i = 0; i < 0x200000; ++i)
        paged[i] = (uint8_t)((i * 29u) ^ (i >> 8) ^ ((i >> 15) * 37u));
    for (paged_size = 32768; paged_size <= 0x200000; paged_size *= 2u) {
        Cart cart = {0};
        SrGsuProgram program = *device.program;
        program.rom_size = paged_size;
        SrGsu g;
        SrGsuPagedRom map;
        CHECK(cart_load_paged(&cart, SR_CART_MAPPING_LOROM, paged_size, 0));
        CHECK(sr_gsu_init(&g, &program, ram, sizeof ram, cart_read_rom_at, &cart));
        CHECK(sr_gsu_attach(&cart, &g));
        CHECK(sr_gsu_bind_paged(&g, &cart, &map));
        CHECK(g.context == &map && g.read && g.read != cart_read_rom_at);
        decline_mapping(&g, &cart, &map);
        SrGsuRomRead read = g.read;
        cart_reset(&cart);
        CHECK(g.read == read && g.context == &map);
        CHECK(g.read(g.context, paged_size - 1u) == paged[paged_size - 1u]);
        unsigned before = rom_reads;
        CHECK(!g.read(g.context, paged_size) && !g.read(g.context, UINT32_MAX));
        CHECK(rom_reads == before);
        for (unsigned bank = 0; bank < 0x60; ++bank)
            for (unsigned i = 0; i < sizeof addresses / sizeof addresses[0]; ++i)
                check_mapped_address(&g, bank, addresses[i]);

#if SNESRECOMP_ROM_PEEK
        g.rombr = 0;
        g.r[14] = 0x0ffc;
        resident_end = 0x1000;
        check_peek(&g, NULL);
        resident_end = UINT32_MAX;
        check_peek(&g, paged + 0x0ffd);
#endif
        /* Simulate eviction and a patch. Even an identical latch must
         * ask the pager again and use the new byte. */
        g.rombr = 0;
        g.r[14] = 0xfff;
        sr_gsu_latch_rom(&g);
        uint8_t changed = g.romdr ^ 0xff;
        CHECK(cart_read_rom_at(&cart, 0x7000) == paged[0x7000]);
        CHECK(sr_platform_rom_patch(0xfff, &changed, 1));
        sr_gsu_latch_rom(&g);
        CHECK(g.romdr == changed);
        check_mapped_address(&g, 0, 0x8fff);
        before = rom_reads;
        g.rombr = 0x60;
        g.pc = 0x12345;
        sr_gsu_latch_rom(&g);
        CHECK(g.fault == SR_GSU_BAD_BANK && g.fault_pc == g.pc && rom_reads == before);
    }
    free(paged);
    paged = image;
    paged_size = sizeof image;
}
#endif

static void check_mapping_contract(void) {
    Cart cart = *g_snes->cart;
    SrGsuProgram program = *device.program;
    SrGsu g;
    SrGsuPagedRom map;
    CHECK(sr_gsu_init(&g, &program, ram, sizeof ram, cart_read_rom_at, &cart));
    cart.gsu = &g;
    cart.rom = image;
    decline_mapping(&g, &cart, &map);
    cart.rom = NULL;
    CHECK(!sr_gsu_bind_paged(NULL, &cart, &map));
    decline_mapping(&g, NULL, &map);
    decline_mapping(&g, &cart, NULL);
    cart.gsu = &device;
    decline_mapping(&g, &cart, &map);
    cart.gsu = &g;
    cart.type = SR_CART_MAPPING_HIROM;
    decline_mapping(&g, &cart, &map);
    cart.type = SR_CART_MAPPING_LOROM;
    cart.chip = SR_CART_CHIP_NONE;
    decline_mapping(&g, &cart, &map);
    cart.chip = SR_CART_CHIP_SUPERFX;
    g.read = mapped_read;
    decline_mapping(&g, &cart, &map);
    g.read = cart_read_rom_at;
    g.context = g_snes->cart;
    decline_mapping(&g, &cart, &map);
    g.context = &cart;
    g.program = NULL;
    decline_mapping(&g, &cart, &map);
    g.program = &program;
    cart.romSize /= 2;
    decline_mapping(&g, &cart, &map);
    const unsigned invalid[] = {0, 16384, 0x18000, 0x400000};
    for (unsigned i = 0; i < sizeof invalid / sizeof invalid[0]; ++i) {
        cart.romSize = program.rom_size = invalid[i];
        decline_mapping(&g, &cart, &map);
    }
#if SNESRECOMP_ROM_PAGING && !SNESRECOMP_ROM_SHADOW
    check_paged_mapping();
#else
    cart.romSize = program.rom_size = sizeof image;
    decline_mapping(&g, &cart, &map);
#endif
}

static void unexpected_snapshot(SaveLoadInfo *info, void *data, size_t size) {
    (void)info; (void)data; (void)size;
    CHECK(false);
}

/* A high-byte ack changes the next status. Reading the high byte first
 * would splice that new low byte into the previous word. */
static void irq_acked(void *context, bool asserted) {
    SrGsu *g = context;
    CHECK(!asserted);
    g->sfr ^= SR_GSU_Z;
}

static unsigned observed;
static void observe_write(uint16_t address, uint8_t value) {
    CHECK(address == 0x3000 && value == 0x45 && !observed);
    ++observed;
}
static void observe_read(uint16_t address, uint8_t value) {
    CHECK(address == 0x3000 && value == 0x45 && observed == 1);
    ++observed;
}

static void check_bus(void) {
    SaveLoadInfo io = {.func = unexpected_snapshot, .saving = true};
    snes_saveload(g_snes, &io);
    CHECK(io.failed);
    io.saving = io.failed = false;
    snes_saveload(g_snes, &io);
    CHECK(io.failed);
    uint8_t out[2], value;
    CHECK(cpu_read8(&g_cpu, 0x41, 0) == 0xc8);
    CHECK(cpu_read16(&g_cpu, 0xc1, 0x8000) == 0x6745);
    CHECK(cpu_read16(&g_cpu, 3, 0x8000) == 0x6745);
#if SNESRECOMP_ROM_SHADOW
    /* Shadowed ROM checks each byte, so raw CPU spans are unavailable. */
    CHECK(!sr_bus_read_rom_span(0x41, 0x8000, out, 2));
#else
    CHECK(sr_bus_read_rom_span(0x41, 0x8000, out, 2) && out[0] == 0x45 && out[1] == 0x67);
#endif
#if SNESRECOMP_ROM_SHADOW || (SNESRECOMP_ROM_PAGING && !SNESRECOMP_ROM_PEEK)
    CHECK(!sr_bus_peek_rom_span(0xc18000u, out, 2));
#else
    CHECK(sr_bus_peek_rom_span(0xc18000u, out, 2));
#endif
    HdmaCursor rom = scanout_hdma_cursor(g_snes, 0xc18000u);
    const unsigned before = rom_reads;
    cpu_write16(&g_cpu, 0x70, 0x0000, 0x1234);
    CHECK(cpu_read16(&g_cpu, 0x80, 0x6000) == 0x1234);
    CHECK(snes_read(g_snes, 0xf00001u) == 0x12);
    cpu_write16(&g_cpu, 0x70, 0xffff, 0x89ab);
    CHECK(cpu_read16(&g_cpu, 0x70, 0xffff) == 0x89ab);
    CHECK(cpu_read16_bank_wrap(&g_cpu, 0x70, 0xffff) == 0x34ab);
    CHECK(!sr_bus_read_rom_span(0x70, 0x8000, out, 2));
    CHECK(!sr_bus_peek_rom_span(0xf08000u, out, 2));
    HdmaCursor shared = scanout_hdma_cursor(g_snes, 0x700000);
    CHECK(scanout_hdma_span(g_snes, &shared, 2) == ram);
    g_sr_runner_event_mask = SR_EVENT_MASK_REGISTER_ACCESS;
    CHECK(!scanout_hdma_span(g_snes, &shared, 2));
    g_sr_runner_event_mask = 0;
    HdmaCursor wrap = scanout_hdma_cursor(g_snes, 0x70ffff);
    CHECK(!scanout_hdma_span(g_snes, &wrap, 2));
    CHECK(scanout_hdma_read(g_snes, &wrap, &value) && value == 0xab);
    CHECK(wrap.offset == 0x700000u);

    WriteReg(0x3034, 1);
    cpu_write8(&g_cpu, 0xbf, 0x303a, SR_GSU_RAN | SR_GSU_RON);
    WriteRegWord(0x301e, 0xb301);
    CHECK(device.pc == 0x01b301u && (ReadReg(0x3030) & SR_GSU_GO));
    CHECK(!scanout_hdma_span(g_snes, &shared, 2));
    cpu_write16(&g_cpu, 0x70, 0, 0xdddd);
    CHECK(ram[0] == 0x34 && ram[1] == 0x12 && !cpu_read16(&g_cpu, 0x70, 0));
    CHECK(!sr_bus_read_rom_span(0x41, 0x8000, out, 2));
    CHECK(!sr_bus_peek_rom_span(0x038000u, out, 2));
    CHECK(cpu_read8(&g_cpu, 0x41, 0x8000) == sr_gsu_blocked_rom(0x8000));
    CHECK(scanout_hdma_read(g_snes, &rom, &value) && value == sr_gsu_blocked_rom(0x8000));
    CHECK(rom_reads == before);
    CHECK(device.read(device.context, 0x18000) == 0x45);
    CHECK(sr_gsu_step(&device, 1) == 1);
    CHECK(!(cpu_read8(&g_cpu, 0x80, 0x3030) & SR_GSU_GO) && (device.sfr & SR_GSU_IRQ));
    device.irq = irq_acked;
    device.irq_context = &device;
    CHECK(cpu_read16(&g_cpu, 0x3f, 0x3030) == SR_GSU_IRQ);
    CHECK(device.sfr == SR_GSU_Z);
    device.sfr |= SR_GSU_IRQ;
    CHECK(cpu_read16_dp(&g_cpu, 0x3030) == (SR_GSU_IRQ | SR_GSU_Z));
    device.sfr |= SR_GSU_IRQ;
    CHECK(ReadRegWord(0x3030) == SR_GSU_IRQ);
    device.irq = NULL;
    CHECK(!(ReadRegWord(0x3030) & SR_GSU_IRQ));
    CHECK(scanout_hdma_span(g_snes, &shared, 2) == ram);
    g_snes_register_write_hook = observe_write;
    g_snes_hardware_read_hook = observe_read;
    snes_write(g_snes, 0x813000u, 0x45);
    CHECK(snes_readReg(g_snes, 0x3000u) == 0x45 && snes_read(g_snes, 0x003000u) == 0x45);
    CHECK(observed == 2);
    g_snes_register_write_hook = NULL;
    g_snes_hardware_read_hook = NULL;
    CHECK(scanout_hdma_read(g_snes, &rom, &value) && value == 0x67);
}

static void upload(uint8_t bank, uint16_t address, unsigned bytes, unsigned dest, bool fast) {
    g_sr_dma_fast = fast;
    g_ppu->vramIncrement = 1;
    g_ppu->vramIncrementOnHigh = true;
    g_ppu->vramPointer = (uint16_t)dest;
    g_dma->channel[0] = (DmaChannel){.mode = 1, .bAdr = 0x18, .aBank = bank,
                                     .aAdr = address, .size = (uint16_t)bytes};
    dma_startDma(g_dma, 1, false);
    dma_run_to_idle(g_dma);
    CHECK(!g_dma->dmaBusy && g_dma->channel[0].aAdr == (uint16_t)(address + bytes));
    CHECK(g_ppu->vramPointer == dest + bytes / 2);
}

static void check_dma(void) {
    const unsigned before = rom_reads;
    for (unsigned i = 0; i < sizeof ram; ++i) ram[i] = (uint8_t)(i ^ (i >> 8));
    CHECK(dma_fast_source(g_snes, 0x00, 0x6000, 0x2000) == ram);
    CHECK(!dma_fast_source(g_snes, 0x00, 0x6000, 0x2001));
    CHECK(!dma_fast_source(g_snes, 0x70, 0xffff, 2));
    CHECK(!dma_fast_source(g_snes, 0x00, 0x3030, 2));
    for (unsigned phase = 0; phase < 2; ++phase) {
        const unsigned src = 0x2c00u + phase * 0x2a00u, dest = phase * 0x1500u;
        CHECK(dma_fast_source(g_snes, 0x70, src, 0x2a00) == ram + src);
        upload(0x70, src, 0x2a00, dest, true);
        upload(0x70, src, 0x2a00, dest + 0x3000, false);
        for (unsigned i = 0; i < 0x1500u; ++i) {
            const unsigned at = src + 2u * i;
            CHECK(g_ppu->vram[dest + i] == (ram[at] | ram[at + 1u] << 8));
            CHECK(g_ppu->vram[dest + i] == g_ppu->vram[dest + 0x3000 + i]);
        }
    }
    cpu_write16(&g_cpu, 0, 0x301e, 0xb301);
    CHECK(device.sfr & SR_GSU_GO);
    CHECK(!dma_fast_source(g_snes, 0x70, 0x2c00, 4));
    CHECK(!dma_fast_source(g_snes, 0xc1, 0x8000, 2));
    CHECK(dma_rom_span(g_snes->cart, 0x70, 0x2c00, 4).region == SR_CART_REGION_UNMAPPED);
    upload(0x70, 0x2c00, 4, 0, true);
    upload(0x70, 0x2c00, 4, 2, false);
    CHECK(g_ppu->vram[0] == g_ppu->vram[2] && g_ppu->vram[1] == g_ppu->vram[3]);
    CHECK(!g_ppu->vram[0] && !g_ppu->vram[1]);
    upload(0xc1, 0x8000, 2, 0, true);
    CHECK(g_ppu->vram[0] == (sr_gsu_blocked_rom(0x8000) | sr_gsu_blocked_rom(0x8001) << 8));
    CHECK(rom_reads == before);
    cart_reset(g_snes->cart);
    CHECK(!(device.sfr & SR_GSU_GO));
    upload(0x41, 0x8000, 2, 0, true);
    CHECK(g_ppu->vram[0] == 0x6745);
}

/* Require the predicted path as well as byte-identical WRAM. Exercise
 * the hook and observer fallbacks independently of the scalar oracle. */
static unsigned wram_writes;
static void observe_wram(uint32_t offset, uint8_t old_value, uint8_t new_value) {
    CHECK(offset == ((0x1fffeu + wram_writes) & kSnesWramMask));
    CHECK(old_value == 0xc5 && new_value == ram[0x0511 + wram_writes]);
    ++wram_writes;
}

static void check_wram_transfer(uint8_t bank, uint16_t addr, unsigned bytes,
                                unsigned dest, bool fixed, bool eligible) {
    static uint8_t expected[kSnesWramSize];
    const DmaChannel source = {.bAdr = 0x80, .aBank = bank, .aAdr = addr,
                                .size = (uint16_t)bytes, .fixed = fixed};
    for (int pass = 0; pass < 2; ++pass) {
        memset(g_snes->ram, 0xc5, kSnesWramSize);
        g_snes->ramAdr = dest;
        wram_writes = 0;
        DmaChannel *c = &g_dma->channel[0];
        *c = source;
        dma_startDma(g_dma, 1, false);
        g_sr_dma_fast = pass != 0;
        if (pass) {
            CHECK(dma_fast_path(g_dma, c) == eligible);
            if (!eligible) CHECK(c->dmaActive && g_snes->ramAdr == dest && !wram_writes);
        }
        dma_run_to_idle(g_dma);
        CHECK(!g_dma->dmaBusy && !g_dma->dmaTimer && !c->dmaActive && !c->offIndex && !c->size);
        CHECK(c->aAdr == (uint16_t)(addr + (fixed ? 0 : bytes)));
        CHECK(g_snes->ramAdr == ((dest + bytes) & kSnesWramMask));
        if (g_snes_wram_write_hook) CHECK(wram_writes == bytes);
        if (!pass) memcpy(expected, g_snes->ram, sizeof expected);
        else CHECK(!memcmp(g_snes->ram, expected, sizeof expected));
    }
}

static void check_wram_dma(void) {
    for (unsigned i = 0; i < sizeof ram; ++i) ram[i] = (uint8_t)(i ^ (i >> 8));
    check_wram_transfer(0x70, 0x0222, 672, 0x1301, false, true);
    check_wram_transfer(0xf1, 0, 65536, 0x1ffed, false, true);
    check_wram_transfer(0x80, 0x6fff, 257, 0x1ffff, false, true);
    check_wram_transfer(0x70, 0xffff, 2, 5, false, false);
    check_wram_transfer(0x00, 0x7fff, 2, 11, false, false);
    check_wram_transfer(0x70, 0, 16, 5, true, false);
    check_wram_transfer(0x7e, 0x0100, 17, 0x101, false, false);
    check_wram_transfer(0x00, 0x0111, 5, 0x112, false, false);
    device.ram_size = 32768;
    check_wram_transfer(0x70, 0x7ff0, 32, 3, false, false);
    device.ram_size = sizeof ram;
    device.ram = g_snes->ram;
    check_wram_transfer(0x70, 0x0400, 16, 0x401, false, false);
    device.ram = ram;
    const unsigned before = rom_reads;
    device.sfr |= SR_GSU_GO;
    device.scmr = SR_GSU_RON | SR_GSU_RAN;
    check_wram_transfer(0x70, 0, 31, 3, false, false);
    check_wram_transfer(0x41, 0x8000, 31, 3, false, false);
    CHECK(rom_reads == before);
    device.scmr = SR_GSU_RON;
    check_wram_transfer(0x70, 0, 31, 3, false, true);
    device.sfr &= ~SR_GSU_GO;
    check_wram_transfer(0x41, 0x7fff, 11, 0x1fffc, false, true);
    check_wram_transfer(0x03, 0x8000, 7, 0x1fffe, true, true);
    g_snes_wram_write_hook = observe_wram;
    check_wram_transfer(0x70, 0x0511, 11, 0x1fffe, false, false);
    g_snes_wram_write_hook = NULL;
    g_sr_runner_event_mask = SR_EVENT_MASK_REGISTER_ACCESS;
    check_wram_transfer(0x70, 0x0511, 11, 0x1fffe, false, false);
    g_sr_runner_event_mask = SR_EVENT_MASK_MEMORY_WRITE;
    check_wram_transfer(0x70, 0x0511, 11, 0x1fffe, false, false);
    g_sr_runner_event_mask = 0;
    device.sfr = SR_GSU_IRQ;
    DmaChannel ack = {.bAdr = 0x80, .aAdr = 0x3031, .size = 1};
    CHECK(!dma_fast_path(g_dma, &ack) && device.sfr == SR_GSU_IRQ);
    g_dma->channel[0] = ack;
    dma_startDma(g_dma, 1, false);
    const uint32_t dest = g_snes->ramAdr;
    dma_run_to_idle(g_dma);
    CHECK(!device.sfr && g_snes->ram[dest] == (SR_GSU_IRQ >> 8));
}

/* Polling $2137 must eventually change both counters. Each low/high
 * pair reads the same latch even across an H counter carry. */
static void check_counters(void) {
    snes_setBeamPosition(g_snes, 252u * 4u, 12);
    (void)snes_readBBus(g_snes, 0x37);
    unsigned lo = snes_readBBus(g_snes, 0x3c);
    unsigned hi = snes_readBBus(g_snes, 0x3c) & 1u;
    CHECK((lo | (hi << 8)) == 260);
    CHECK(g_snes->vPos == 12);
    for (unsigned i = 0; i < 16; ++i) (void)snes_readBBus(g_snes, 0x37);
    CHECK(g_snes->vPos == 13);
}

int main(void) {
    setup();
    check_rom_latch();
    check_rom_stream();
    check_mapping_contract();
    check_bus();
    check_dma();
    check_wram_dma();
    check_counters();
    cart_set_chip(g_snes->cart, SR_CART_CHIP_NONE);
    CHECK(!g_snes->cart->gsu && cpu_read8(&g_cpu, 0x70, 0x2c00) == 0xa9);
    /* A plain LoROM board can expose SRAM under that same address.
     * Decoding this range as a ROM mirror would return 0xa9. */
    g_snes->cart->ramSize = 8192;
    g_snes->cart->ram = calloc(1, g_snes->cart->ramSize);
    CHECK(g_snes->cart->ram);
    g_snes->cart->ram[0x11] = 0x42;
    check_wram_transfer(0x70, 0x0011, 4, 0x301, false, false);
    CHECK(g_snes->ram[0x301] == 0x42);
    check_wram_transfer(0x70, 0x0011, 4, 0x301, true, false);
    CHECK(g_snes->ram[0x304] == 0x42);
    snes_free(g_snes);
    return 0;
}
