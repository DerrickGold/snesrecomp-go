/* Reuse the registry/observer harness for both paged cartridge mappings. */
#define main cpu_contract_unused_main
#include "cpu_state_test.c"
#undef main
#include "snes/dsp1.h"
#include "snesrecomp/game/promoted.h"
#include "promoted_pointer_internal.h"
#include "snesrecomp/platform_hooks.h"
enum { kTestRomSize = 0x80000u };
uint16 sr_test_cpp_bus_read16(CpuState *, uint8, uint16);
uint8 sr_test_cpp_bus_read8(CpuState *, uint8, uint16);

#if SNESRECOMP_ROM_PAGING
static uint8_t page_bytes[32];
static uint32_t page_number=UINT32_MAX;
uint8_t sr_platform_rom_read8(uint32_t offset) {
    if (offset>=kTestRomSize) {check(0,"pager received unnormalized address"); return 0;}
    if(page_number!=offset/sizeof page_bytes) {
        page_number=offset/sizeof page_bytes;
        memcpy(page_bytes,rom+page_number*sizeof page_bytes,sizeof page_bytes);
    }
    return page_bytes[offset%sizeof page_bytes];
}
#if SNESRECOMP_ROM_WORD_ACCESS
static unsigned word_reads;
uint16_t sr_platform_rom_read16(uint32_t offset) {
    ++word_reads;
    const uint16_t low = sr_platform_rom_read8(offset);
    return low | ((uint16_t)sr_platform_rom_read8(offset + 1u) << 8);
}
#endif
#if SNESRECOMP_ROM_PEEK
static unsigned peeks;
bool sr_platform_rom_peek(uint32_t offset, void *dest, size_t size) {
    ++peeks;
    const size_t at = offset % sizeof page_bytes;
    if (page_number != offset / sizeof page_bytes || size > sizeof page_bytes - at)
        return false;
    memcpy(dest, page_bytes + at, size);
    return true;
}
#endif
static unsigned span_copies;
void sr_platform_rom_copy(uint32_t offset,void *dest,size_t size) {
    ++span_copies;
    for(size_t i=0;i<size;++i) ((uint8_t *)dest)[i]=sr_platform_rom_read8(offset+i);
}
uint8 RtlReadRomByteAt(uint32 offset) { return g_rom ? g_rom[offset] : sr_platform_rom_read8(offset); }
#endif
#if SNESRECOMP_ROM_PAGING || SNESRECOMP_ROM_SHADOW
static unsigned observed_reads;
uint8 RomReadByte(uint32 address) {
    ++observed_reads;
    return rom[address & (kTestRomSize - 1u)];
}
#endif

static unsigned chip_access;
static uint8_t chip_bytes[2];
static bool chip_status[2];
static uint8_t chip_read(Dsp1 *d,bool status) {
    (void)d;
    unsigned i=chip_access++;
    if(i<2) chip_status[i]=status;
    return (uint8_t)(i*23u+7u+(status?0x80u:0));
}
static void chip_write(Dsp1 *d,bool status,uint8_t value) {
    (void)d;
    unsigned i=chip_access++;
    if(i<2) {chip_bytes[i]=value;chip_status[i]=status;}
}

#if SNESRECOMP_FAST_BUS_DSP1_WORDS
static unsigned streams;
static int chip_raster(Dsp1 *d, uint8_t *ab, uint8_t *cd, unsigned rows) {
    check(d && ab == g_ram + 2 && cd == g_ram + 0x1ff8 && rows == 2, "bad raster span");
    ++streams;
    return 0xffff;
}
#endif

static unsigned chip_words;
static uint16_t chip_read_word(Dsp1 *d, bool status) {
    ++chip_words;
    const uint16_t lo = chip_read(d, status);
    return lo | ((uint16_t)chip_read(d, status) << 8);
}
static void chip_write_word(Dsp1 *d, bool status, uint16_t value) {
    ++chip_words;
    chip_write(d, status, (uint8_t)value);
    chip_write(d, status, (uint8_t)(value >> 8));
}

static void test_peek(Cart *cart) {
    uint8_t out[4] = {0};
    const int type = cart->type;
    cart->type = SR_CART_MAPPING_HIROM;
    const uint64_t before = g_main_cpu_cycles_estimate;
    check(!sr_bus_peek_rom_span(0x7e8000, out, 4) &&
          !sr_bus_peek_rom_span(0x002140, out, 4) &&
          !sr_bus_peek_rom_span(0x808000, out, 0) &&
          !sr_bus_peek_rom_span(0xfffffe, out, 4) &&
          !sr_bus_peek_rom_span(0x80fffe, out, 4), "unsafe peek span");
#if SNESRECOMP_ROM_SHADOW
    check(!sr_bus_peek_rom_span(0xc00007, out, 4), "shadow peek");
#else
    if (g_rom) {
        check(sr_bus_peek_rom_span(0xc00007, out, 4) && !memcmp(out,rom+7,4), "HiROM peek");
        check(sr_bus_peek_rom_span(0xc0fffe, out, 4) && !memcmp(out,rom+0xfffe,4), "linear crossing");
        cart->type = SR_CART_MAPPING_LOROM;
        check(sr_bus_peek_rom_span(0x838001, out, 4) && !memcmp(out,rom+0x18001,4), "LoROM peek");
        check(!sr_bus_peek_rom_span(0xc00007, out, 4), "lower LoROM");
    }
#if SNESRECOMP_ROM_PAGING
    else {
        span_copies=0;
        page_number=UINT32_MAX;
        check(!sr_bus_peek_rom_span(0xc00007, out, 4) && page_number==UINT32_MAX &&
              !out[0] && !out[1] && !out[2] && !out[3], "failed peek changed state");
        sr_platform_rom_read8(7);
#if SNESRECOMP_ROM_PEEK
        const unsigned start=peeks;
        check(sr_bus_peek_rom_span(0xc00007, out, 4) && !memcmp(out,rom+7,4), "resident peek");
        check(!sr_bus_peek_rom_span(0xc0001f, out, 4) && !memcmp(out,rom+7,4) &&
              peeks==start+2, "partial page must decline");
#else
        check(!sr_bus_peek_rom_span(0xc00007, out, 4), "missing peek hook");
#endif
        check(page_number==0 && !span_copies,"speculative read changed paging");
    }
#endif
#endif
    check(g_main_cpu_cycles_estimate==before, "peek advanced clocks");
    cart->type = type;
}

static void test_rom_span(Cart *cart) {
    uint8_t data[8];
    const uint32_t size = cart->romSize;
#if !SNESRECOMP_ROM_SHADOW
    /* Both mappers wrap the bank number. Include an unaligned word,
     * a cache-page crossing, and an exact end-of-bank read. */
    for (unsigned hi = 0; hi < 2; ++hi) {
        cart->type = hi ? SR_CART_MAPPING_HIROM : SR_CART_MAPPING_LOROM;
        const uint32_t base = hi ? 0x38000u : 0x18000u;
        const uint16_t sites[] = {0x8000u, 0x801du, 0xfff8u};
        for (unsigned i = 0; i < sizeof sites / sizeof sites[0]; ++i) {
#if SNESRECOMP_ROM_PAGING
            span_copies = 0;
#endif
            check(sr_bus_read_rom_span(0x83, sites[i], data, sizeof data) &&
                  memcmp(data, rom + base + (sites[i] & 0x7fffu), sizeof data) == 0,
                  "mapped record differs from image");
#if SNESRECOMP_ROM_PAGING
            check(span_copies == (g_rom == NULL), "expected a single paged copy");
#endif
        }
    }
    cart->romSize = 0x8006;
    check(sr_bus_read_rom_span(0, 0x8000, data, 6), "exact physical bound");
#else
    check(!sr_bus_read_rom_span(0, 0x8000, data, sizeof data), "shadow bypass");
#endif
    memset(data, 0xa5, sizeof data);
    const uint16_t reg = last_register;
    const uint64_t cycles = g_main_cpu_cycles_estimate;
#if SNESRECOMP_ROM_PAGING
    span_copies = 0;
#endif
    cart->romSize = 0x8006;
    check(!sr_bus_read_rom_span(0, 0x8000, data, 7), "physical wrap");
    cart->romSize = size;
    cart->type = 0xff;
    check(!sr_bus_read_rom_span(0, 0x8000, data, 2), "unsupported mapper");
    cart->type = SR_CART_MAPPING_HIROM;
    check(!sr_bus_read_rom_span(0, 0xfff9, data, 8) &&
          !sr_bus_read_rom_span(0, 0x8000, data, UINT32_MAX) &&
          !sr_bus_read_rom_span(0, 0x8000, NULL, 2) &&
          !sr_bus_read_rom_span(0, 0x8000, data, 0), "invalid span");
    g_sr_runner_event_mask = SR_EVENT_MASK_REGISTER_ACCESS;
    check(!sr_bus_read_rom_span(0x7e, 0x8000, data, 2) &&
          !sr_bus_read_rom_span(0x7f, 0x8000, data, 2) &&
          !sr_bus_read_rom_span(0, 0x4210, data, 2) &&
          !sr_bus_read_rom_span(0x80, 0x2140, data, 2) &&
          !sr_bus_read_rom_span(0x80, 0x7fff, data, 2), "non-ROM span");
    g_sr_runner_event_mask = 0;
    check(last_register == reg && g_main_cpu_cycles_estimate == cycles,
          "failed span touched a hardware register");
    for (unsigned i = 0; i < sizeof data; ++i)
        check(data[i] == 0xa5, "failed span altered destination");
#if SNESRECOMP_ROM_PAGING
    check(!span_copies, "failed span visited pager");
#endif
}

int main(void) {
    CpuState cpu; cpu_state_init(&cpu,g_ram);
    Cart cart={0}; Snes snes={0}; snes.cart=&cart; g_snes=&snes;
    cart.type=SR_CART_MAPPING_HIROM; cart.romSize=kTestRomSize;
    for(unsigned i=0;i<sizeof rom;++i) rom[i]=(uint8_t)(i*29u+(i>>7)+(i>>15));
    for(unsigned i=0;i<sizeof g_ram;++i) g_ram[i]=(uint8_t)(i*11u+(i>>9));
#if SNESRECOMP_COMPACT_SHIPPING
    g_sr_runner_event_mask = 0;
    check(sr_unobserved_wram(3), "unwatched math rejected");
    cpu_write8(&cpu, 0x80, 0x4202, 0x87);
    cpu_write8(&cpu, 0, 0x4203, 0x91);
    check(cpu_read8(&cpu, 0, 0x4216) == (uint8)(0x87 * 0x91) &&
          cpu_read8(&cpu, 0xbf, 0x4217) == (0x87 * 0x91 >> 8), "byte multiplier");
    uint64_t start = g_main_cpu_cycles_estimate;
    cpu_write16(&cpu, 0, 0x4202, 0xffff);
    check(cpu_read16(&cpu, 0, 0x4216) == 0xfe01, "word multiplier");
    uint64_t cost = g_main_cpu_cycles_estimate - start;
    start = g_main_cpu_cycles_estimate;
    sr_commit_multiply(3, 6, 2);
    check(snes.multiplyA == 3 && snes.multiplyResult == 6 && cost != 0 &&
          g_main_cpu_cycles_estimate - start == cost, "multiplier access accounting");
    g_sr_runner_event_mask = SR_EVENT_MASK_MEMORY_WRITE;
    check(!sr_unobserved_wram(0), "memory watch was bypassed");
    g_sr_runner_event_mask = SR_EVENT_MASK_REGISTER_ACCESS;
    check(!sr_unobserved_wram(2), "register watch was bypassed");
    cpu_write16(&cpu, 0, 0x4202, 0xabcd);
    check(last_register == 0x4202 && last_register_value == 0xabcd &&
          cpu_read16(&cpu, 0, 0x4216) == 0xa55a && last_register == 0x4216 &&
          snes.multiplyResult == 6, "watched multiply bypassed bus");
    g_sr_runner_event_mask = 0;
    g_snes = NULL;
    check(!sr_unobserved_wram(1), "missing register file accepted");
    g_snes = &snes;
#endif
    for(unsigned paged=0;paged<2;++paged) {
#if !SNESRECOMP_ROM_PAGING
        if(paged) continue;
#endif
        g_rom=paged?NULL:rom;
        test_peek(&cart);
        test_rom_span(&cart);
        cart.type = SR_CART_MAPPING_HIROM;
        /* The harness supplies a different mapped read stub for each
         * storage mode. Preserve the original bus path on every miss. */
        const uint16 sites[] = {0x1f, 0xffff, 0x1f};
        for (unsigned i = 0; i < 3; ++i) {
            if (i == 2) cart.romSize = 0x20020;
            const uint16 addr = sites[i];
            const uint16 expected = cpu_read16_bank_wrap(&cpu, 0xc2, addr);
            check(sr_promoted_pointer_word(&cpu, 0xc20000u, addr) == expected,
                  "promoted pointer at page, bank or physical boundary");
        }
#if SNESRECOMP_ROM_PAGING && SNESRECOMP_ROM_PEEK && !SNESRECOMP_ROM_SHADOW
        if (paged) {
            sr_platform_rom_read8(0x20000);
            const unsigned start = peeks;
            check(sr_promoted_pointer_word(&cpu, 0xc20000u, 7) ==
                  (rom[0x20007] | ((uint16)rom[0x20008] << 8)) && peeks == start + 1,
                  "resident jump table word should use a single peek");
        }
#endif
        cart.romSize = kTestRomSize;
#ifndef SNESRECOMP_FAST_BUS_HIROM_SIZE
        cart.type = SR_CART_MAPPING_LOROM;
        /* An image boundary in the middle of a bank still wraps. */
        cart.romSize = 0x8006u;
        check(cpu_read16_bank_wrap(&cpu, 1, 0x8005) == (rom[0x8005] | ((uint16)rom[0] << 8)),
              "pointer crossed the physical end of a ROM");
        cart.romSize = kTestRomSize;
#if SNESRECOMP_ROM_WORD_ACCESS
        if (paged) {
            const unsigned before = word_reads;
            check(cpu_read16_bank_wrap(&cpu, 0x83, 0x801f) == (rom[0x1801f] | ((uint16)rom[0x18020] << 8))
                  && word_reads == before + 1u, "LoROM pointer missed the word hook across a page");
        }
#endif
#endif
        for(unsigned bank=0;bank<256;++bank) {
            for(unsigned address=0x8000;address<0xffff;++address) {
                uint8_t b=(cpu_read8)(&cpu,bank,address);
                uint16_t w=b | ((uint16_t)(cpu_read8)(&cpu,bank,address+1u)<<8);
                if(sr_bus_read8(&cpu,bank,address)!=b || sr_bus_read16(&cpu,bank,address)!=w ||
                   cpu_read16_bank_wrap(&cpu,bank,address)!=w) {
                    fprintf(stderr,"bus mismatch paged=%u bank=%02x addr=%04x\n",paged,bank,address); return 1;
                }
            }
            check(sr_test_cpp_bus_read8(&cpu,bank,0x8fff)==sr_bus_read8(&cpu,bank,0x8fff) &&
                  sr_test_cpp_bus_read16(&cpu,bank,0x8fff)==sr_bus_read16(&cpu,bank,0x8fff),
                  "C++ paged bus linkage/semantics differ");
            /* Includes general-bus fallback, bank crossing, and low-WRAM edge. */
            const uint16_t edges[]={0x1ffe,0x1fff,0x2000,0x5fff,0x7fff,0xffff};
            for(unsigned i=0;i<sizeof edges/sizeof edges[0];++i) {
                uint16_t a=edges[i];
                uint16_t expected=(cpu_read8)(&cpu,bank,a);
                expected|=(uint16_t)(cpu_read8)(&cpu,bank,(uint16_t)(a+1u))<<8;
                check(cpu_read16_bank_wrap(&cpu,bank,a)==expected,"bank-wrapped pointer mismatch");
                check(sr_bus_read8(&cpu,bank,a)==(cpu_read8)(&cpu,bank,a),"byte edge mismatch");
                check(sr_bus_read16(&cpu,bank,a)==(cpu_read16)(&cpu,bank,a),"word edge mismatch");
            }
        }
    }
#if SNESRECOMP_ROM_WORD_ACCESS
    check(word_reads>0,"word hook unused");
#endif
    g_rom=rom;
#if SNESRECOMP_ROM_SHADOW
    observed_reads = 0;
    (void)sr_test_cpp_bus_read8(&cpu, 0xc1, 0x8123);
    (void)sr_test_cpp_bus_read16(&cpu, 0xc1, 0x8fff);
    check(observed_reads == 3, "specialized bus bypassed ROM shadow validation");
#endif
    cart.type=SR_CART_MAPPING_HIROM;
    Dsp1Ops ops={.read=chip_read,.write=chip_write};
    cart.chip=SR_CART_CHIP_DSP1;cart.dsp1=(Dsp1 *)(void *)&chip_access;cart.dsp1_ops=&ops;
    for(unsigned bank=0;bank<256;++bank) {
        const uint16_t sites[]={0x6000,0x6ffe,0x6fff,0x7000,0x7ffe,0x7fff};
        for(unsigned i=0;i<sizeof sites/sizeof sites[0];++i) {
            const uint16_t a=sites[i];
            chip_access=0; uint8 lo=(cpu_read8)(&cpu,bank,a);uint8 hi=(cpu_read8)(&cpu,bank,a+1u);
            unsigned expected_count=chip_access;bool status0=chip_status[0],status1=chip_status[1];
            chip_access=0;uint16 word=sr_bus_read16(&cpu,bank,a);
            check(word==(uint16)(lo|((uint16)hi<<8)) && chip_access==expected_count &&
                  (!chip_access || (chip_status[0]==status0 && (chip_access<2 || chip_status[1]==status1))),
                  "DSP word read reordered data/status accesses");
            chip_access=0;cpu_write8(&cpu,bank,a,0x35);cpu_write8(&cpu,bank,a+1u,0xa9);
            expected_count=chip_access;status0=chip_status[0];status1=chip_status[1];
            uint8_t byte0=chip_bytes[0],byte1=chip_bytes[1];
            chip_access=0;cpu_write16(&cpu,bank,a,0xa935);
            check(chip_access==expected_count && (!chip_access ||
                (chip_status[0]==status0 && chip_bytes[0]==byte0 &&
                 (chip_access<2 || (chip_status[1]==status1 && chip_bytes[1]==byte1)))),
                 "DSP word write reordered data/status accesses");
        }
    }
    /* Also test a chip that provides the optional word methods. They are
     * valid only for contiguous bytes on one port, without observers. */
#if SNESRECOMP_FAST_BUS_DSP1_WORDS
    check(sr_promoted_raster(&cpu, 0x7000, 0x6000, 2, 0x1ff8, 2) < 0, "no stream handler");
    ops.raster = chip_raster;
    check(sr_promoted_raster(&cpu, 0x7000, 0x6000, 2, 0x1ff8, 2) == 0xffff, "HiROM raster");
#endif
    ops.read_word = chip_read_word;
    ops.write_word = chip_write_word;
    const uint16_t ports[] = {0x6000, 0x6111, 0x6ffe, 0x6fff, 0x7000, 0x7ffe, 0x7fff};
    const SrEventMask masks[] = {0, SR_EVENT_MASK_REGISTER_ACCESS, SR_EVENT_MASK_MEMORY_WRITE};
    for (unsigned m = 0; m < sizeof masks / sizeof masks[0]; ++m) {
        g_sr_runner_event_mask = masks[m];
        for (unsigned i = 0; i < sizeof ports / sizeof ports[0]; ++i) {
            const uint16_t a = ports[i];
            const unsigned pair = SNESRECOMP_FAST_BUS_DSP1_WORDS &&
                                  !(masks[m] & SR_EVENT_MASK_REGISTER_ACCESS) &&
                                  a != 0x6fff && a != 0x7fff;
            const unsigned pair_write = pair && !(masks[m] & SR_EVENT_MASK_MEMORY_WRITE);
            chip_access = chip_words = 0;
            const uint16_t low = (cpu_read8)(&cpu, 0x9f, a);
            const uint16_t high = (cpu_read8)(&cpu, 0x9f, a + 1u);
            chip_access = 0;
            const uint16_t got = sr_bus_read16(&cpu, 0x9f, a);
            check(got == (low | (high << 8)) && chip_words == pair,
                  "optional DSP read selected for wrong port, policy or observer");
            chip_access = chip_words = 0;
            cpu_write16(&cpu, 0x9f, a, 0x8526);
            check(chip_words == pair_write && chip_access == (a == 0x7fff ? 1u : 2u) &&
                  chip_bytes[0] == 0x26 && chip_status[0] == (a >= 0x7000) &&
                  (a == 0x7fff || (chip_bytes[1] == 0x85 && chip_status[1] == (a >= 0x6fff))),
                  "optional DSP write changed byte order, port or observer");
        }
    }
    g_sr_runner_event_mask = 0;
    /* Exercise the dynamic mapper even in this fixed-HiROM build. Parentheses
     * bypass the compile-time HiROM wrappers on these LoROM calls. */
    cart.type = SR_CART_MAPPING_LOROM;
    uint8_t buffer[2] = {0, 0};
#if SNESRECOMP_ROM_PAGING
    g_rom = NULL;
    page_number = UINT32_MAX;
#endif
    check(!sr_bus_read_rom_span(0x20, 0x8000, buffer, 2) &&
          !sr_bus_peek_rom_span(0xbfc000, buffer, 2), "ROM spans declined on DSP ports");
#if SNESRECOMP_FAST_BUS_DSP1_WORDS
    check(sr_promoted_raster(&cpu, 0xa0c000, 0xa08000, 2, 0x1ff8, 2) == 0xffff, "LoROM raster");
    const unsigned bad[][5] = {
        {0x20c000,0x208000,2,0x1ff8,3}, {0x20c000,0x208000,3,0x1ff8,2},
        {0x20c000,0x208000,2,0x1ff8,0}, {0x20c000,0x208000,2,0x2000,1},
        {0x20ffff,0x208000,2,0x1ff8,2}, {0x20c000,0x20bfff,2,0x1ff8,2},
        {0x208000,0x20c000,2,0x1ff8,2}, {0x20c000,0x218000,2,0x1ff8,2},
        {0x10c000,0x108000,2,0x1ff8,2}, {0x20c000,0x20c000,2,0x1ff8,2}
    };
    for (unsigned i = 0; i < sizeof bad / sizeof *bad; ++i) {
        const unsigned *v = bad[i];
        check(sr_promoted_raster(&cpu,v[0],v[1],v[2],v[3],v[4]) < 0, "invalid stream accepted");
    }
    g_sr_runner_event_mask = SR_EVENT_MASK_REGISTER_ACCESS;
    check(sr_promoted_raster(&cpu, 0x20c000, 0x208000, 2, 0x1ff8, 2) < 0, "register observer");
    g_sr_runner_event_mask = SR_EVENT_MASK_MEMORY_WRITE;
    check(sr_promoted_raster(&cpu, 0x20c000, 0x208000, 2, 0x1ff8, 2) < 0, "WRAM observer");
    g_sr_runner_event_mask = 0;
    check(streams == 2, "declined stream touched DSP");
#endif
    const uint16_t lo_ports[] = {0x8000, 0x8fff, 0x9000, 0xbffe, 0xbfff, 0xc000, 0xfffe, 0xffff};
    for (unsigned i = 0; i < sizeof lo_ports / sizeof lo_ports[0]; ++i) {
        const uint16_t a = lo_ports[i];
        const unsigned pair = SNESRECOMP_FAST_BUS_DSP1_WORDS && a != 0xbfff && a != 0xffff;
        const unsigned accesses = a == 0xffff ? 1 : 2;
        chip_words = chip_access = 0;
        const uint16_t low = (cpu_read8)(&cpu, 0x20, a);
        const uint16_t high = (cpu_read8)(&cpu, 0x20 + (a == 0xffff), (uint16_t)(a + 1u));
        chip_access = 0;
        check((cpu_read16)(&cpu, 0x20, a) == (low | (high << 8)) &&
              chip_words == pair && chip_access == accesses,
              "LoROM DSP word must preserve status and bank transitions");
#ifndef SNESRECOMP_FAST_BUS_HIROM_SIZE
        chip_words = chip_access = 0;
        const uint16_t pointer_high = a == 0xffff ? cpu.ram[0] : high;
        check(cpu_read16_bank_wrap(&cpu, 0x20, a) == (low | (pointer_high << 8)) &&
              chip_words == pair && chip_access == accesses,
              "LoROM pointer lost a DSP access or crossed a bank");
#endif
        chip_words = chip_access = 0;
        (cpu_write16)(&cpu, 0xbf, a, 0x8526);
        check(chip_words == pair && chip_access == accesses &&
              chip_bytes[0] == 0x26 && chip_status[0] == (a >= 0xc000) &&
              (a == 0xffff || (chip_bytes[1] == 0x85 && chip_status[1] == (a >= 0xbfff))),
              "LoROM DSP write preserves byte order and A14");
    }
#if SNESRECOMP_ROM_PAGING
    check(page_number == UINT32_MAX, "DSP read fell through to paged ROM");
#endif
    printf("Cartridge bus and DSP byte-order equivalence: paging=%d\n",SNESRECOMP_ROM_PAGING);
    return failures?1:0;
}
