#include "snesrecomp/gsu_ops.h"
#include <stddef.h>
#include <string.h>
#include "gsu_pixel.h"
#include "snesrecomp/runtime_config.h"
#if SNESRECOMP_SUPERFX
#include "cart_rom.h"

bool sr_gsu_attach(Cart *c, SrGsu *g) {
    if (!c || !g || !g->program || c->type != SR_CART_MAPPING_LOROM ||
        c->romSize != g->program->rom_size || c->chip == SR_CART_CHIP_DSP1)
        return false;
    cart_set_chip(c, SR_CART_CHIP_SUPERFX);
    c->gsu = g;
    return true;
}
#endif

static bool valid_size(uint32_t size, uint32_t max) {
    return size >= 32768 && size <= max && !(size & (size-1));
}

bool sr_gsu_init(SrGsu *g, const SrGsuProgram *program, uint8_t *ram,
                 uint32_t size, SrGsuRomRead read, void *context) {
    if (!g || !program || !program->run ||
        (program->abi & ~SR_GSU_REQ_ALIGNED_RAM) != SR_GSU_ABI ||
        !valid_size(program->rom_size, 0x200000) || !ram ||
        !valid_size(size, 0x20000) || !read) return false;
    if ((program->abi & SR_GSU_REQ_ALIGNED_RAM) && ((uintptr_t)ram & 1u)) return false;
    *g = (SrGsu){.program=program, .ram=ram, .ram_size=size,
                 .read=read, .context=context};
    return true;
}

void sr_gsu_reset(SrGsu *g) {
    if (g->irq) g->irq(g->irq_context, false);
    *g = (SrGsu){.program=g->program, .ram=g->ram, .ram_size=g->ram_size,
                 .read=g->read, .context=g->context, .irq=g->irq,
                 .irq_context=g->irq_context, .region_hook=g->region_hook,
                 .region_context=g->region_context, .ram_watch=g->ram_watch,
                 .ram_stored=g->ram_stored};
}

void sr_gsu_set_region_hook(SrGsu *g, SrGsuRegionHook hook, void *context) {
    g->region_hook = hook;
    g->region_context = hook ? context : NULL;
}

static void fault(SrGsu *g, SrGsuFault kind) {
    g->fault = kind;
    g->fault_pc = g->pc;
}

/* Called only at labels selected at translation time. Substitutions must
 * finish before returning the bus to either the guest or the host. */
unsigned sr_gsu_offer_region(SrGsu *g, unsigned budget) {
    const unsigned grants = SR_GSU_RON | SR_GSU_RAN;
    if (!g->region_hook || !budget || g->fault || !(g->sfr & SR_GSU_GO) ||
        (g->scmr & grants) != grants || g->starting || g->jump ||
        g->pbr != (g->pc >> 16) || g->r[15] != (uint16_t)(g->pc + 1))
        return 0;

    /* Stage register and pixel state, including any STOP signal. A declined
     * offer cannot change them. External effects such as writes to shared
     * RAM require a positive decision before the first write. */
    SrGsu next = *g;
    next.irq = NULL;
    const unsigned used = g->region_hook(g->region_context, &next, budget);
    if (!used) return 0;

    const bool stopped = !(next.sfr & SR_GSU_GO);
    if (used > budget || (next.pc == g->pc && !stopped) || next.fault ||
        next.starting || next.jump || next.pbr >= 0x60 ||
        next.pbr != (next.pc >> 16) || next.r[15] != (uint16_t)(next.pc + 1) ||
        next.src > 15 || next.dst > 15 || next.scmr != g->scmr ||
        next.instructions != g->instructions || next.program != g->program ||
        next.ram != g->ram || next.ram_size != g->ram_size ||
        next.read != g->read || next.context != g->context ||
        next.region_hook != g->region_hook || next.region_context != g->region_context) {
        fault(g, SR_GSU_BAD_HOOK);
        return 0;
    }
    next.irq = g->irq;
    next.irq_context = g->irq_context;
    next.sfr = (next.sfr & ~SR_GSU_IRQ) | (g->sfr & SR_GSU_IRQ);
    *g = next;
    if (stopped) sr_gsu_stop(g);
    return used;
}

#if SNESRECOMP_SUPERFX && SNESRECOMP_ROM_PAGING && !SNESRECOMP_ROM_SHADOW
#define GSU_PAGED_MAP 1
/* Literal operands and external hooks already have a physical offset.
 * Keep the same bounds check as cart_read_rom_at on that public path. */
static uint8_t paged_read(void *context, uint32_t offset) {
    const SrGsuPagedRom *map = context;
    return offset < map->size ? sr_platform_rom_read8(offset) : 0;
}

/* The top half encodes the mirrored base in 32 KiB units. The low half
 * masks R14 down to the visible part of a bank, even for a 32 KiB ROM.
 * R14 is 16 bits, so it cannot select bits in the encoded base. */
static inline uint32_t paged_offset(const SrGsu *g) {
    const SrGsuPagedRom *map = g->context;
    uint32_t entry = map->bank[g->rombr];
    return ((entry >> 16) << 15) | (g->r[14] & entry);
}
#else
#define GSU_PAGED_MAP 0
#endif

bool sr_gsu_bind_paged(SrGsu *g, struct Cart *cart, SrGsuPagedRom *map) {
#if GSU_PAGED_MAP
    if (!g || !map || !cart || cart->gsu != g || cart->rom ||
        cart->type != SR_CART_MAPPING_LOROM || cart->chip != SR_CART_CHIP_SUPERFX ||
        !g->program || cart->romSize != g->program->rom_size ||
        !valid_size(cart->romSize, 0x200000) ||
        g->read != cart_read_rom_at || g->context != cart) return false;
    map->size = cart->romSize;
    const uint32_t mirror = map->size - 1u;
    for (unsigned b = 0; b < 0x60; ++b) {
        const uint32_t width = b < 0x40 ? 0x8000u : 0x10000u;
        const uint32_t base = (b * width) & mirror;
        map->bank[b] = (base << 1) | ((width - 1u) & mirror);
    }
    g->read = paged_read;
    g->context = map;
    return true;
#else
    (void)g;
    (void)cart;
    (void)map;
    return false;
#endif
}

static inline uint32_t linear_offset(const SrGsu *g) {
    uint32_t bank = g->rombr, addr = g->r[14];
    uint32_t physical = bank < 0x40 ? bank * 32768u + (addr & 32767u)
                                    : bank * 65536u + addr;
    return physical & (g->program->rom_size - 1u);
}

/* The caller has checked ROMBR at the region entry or after ROMB.
 * Never borrow a page pointer across an observable bus operation. */
uint8_t sr_gsu_linear_rom(const SrGsu *g) {
#if GSU_PAGED_MAP
    if (g->read == paged_read && g->rombr < 0x60)
        return sr_platform_rom_read8(paged_offset(g));
#endif
    uint32_t physical = linear_offset(g);
#if SNESRECOMP_SUPERFX
    /* Only the built-in reader guarantees a Cart context. An attached
     * device can still use a custom mapping or an observing callback. */
    if (g->read == cart_read_rom_at)
        return cart_rom_checked_byte(g->context, physical);
#endif
    return g->read(g->context, physical);
}

#if SNESRECOMP_SUPERFX && !SNESRECOMP_ROM_SHADOW
static inline bool stream_overlap(const void *a, size_t len_a, const void *b, size_t len_b) {
    const uintptr_t x = (uintptr_t)a, y = (uintptr_t)b;
    return x >= y ? x - y < len_b : y - x < len_a;
}
#endif

/* R14 names the old latch. Only a guaranteed sequence of increments may
 * fetch missing pages. A side exit can leave any suffix unconsumed. */
static bool rom_stream(const SrGsu *g, uint8_t *dest, unsigned count, bool peek) {
#if SNESRECOMP_SUPERFX && !SNESRECOMP_ROM_SHADOW
    const unsigned grants = SR_GSU_RON | SR_GSU_RAN;
    if (!g || !dest || !count || !g->program || g->fault || !(g->sfr & SR_GSU_GO) ||
        (g->scmr & grants) != grants || g->rombr >= 0x60)
        return false;
    /* Decline both the half-bank alias and the physical image boundary,
     * including a wrap on the very first increment. */
    const unsigned mask = g->rombr < 0x40 ? 0x7fffu : 0xffffu;
    if (count > mask - (g->r[14] & mask)) return false;
    const uint32_t first = linear_offset(g) + 1u;
    uint32_t size = g->program->rom_size;
    if (first >= size || count > size - first) return false;
    if (peek && (stream_overlap(dest, count, g->ram, g->ram_size) ||
                 stream_overlap(dest, count, g, sizeof *g))) return false;
    if (g->read == cart_read_rom_at) {
        const Cart *cart = g->context;
        if (!cart || cart->romSize != size) return false;
        if (cart->rom) {
            /* Guest RAM may borrow part of the image. Stores to that
             * range could change subsequent latches during the loop. */
            const uint8_t *source = cart->rom + first;
            if (stream_overlap(source, count, g->ram, g->ram_size) ||
                (peek && stream_overlap(dest, count, cart->rom, size))) return false;
            memcpy(dest, source, count);
            return true;
        }
    }
#if GSU_PAGED_MAP
    else if (g->read != paged_read) return false;
    if (peek) {
#if SNESRECOMP_ROM_PEEK
        return sr_platform_rom_peek(first, dest, count);
#else
        return false;
#endif
    }
    sr_platform_rom_copy(first, dest, count);
    return true;
#endif
#else
    (void)g;
    (void)dest;
    (void)count;
    (void)peek;
#endif
    return false;
}

bool sr_gsu_linear_rom_stream(const SrGsu *g, uint8_t *dest, unsigned count) {
    return rom_stream(g, dest, count, false);
}

bool sr_gsu_peek_rom_stream(const SrGsu *g, uint8_t *dest, unsigned count) {
    return rom_stream(g, dest, count, true);
}

/* A generated pair consumes the first latch in GETB or GETBH and immediately
 * increments R14. No hook, alternate entry or device handoff can split
 * the two transfers. The word hook handles cache-page splits internally,
 * including eviction of the page holding the low byte. No pointer escapes. */
uint16_t sr_gsu_linear_rom_pair(SrGsu *g, unsigned dst, unsigned updates) {
#if SNESRECOMP_SUPERFX && !SNESRECOMP_ROM_SHADOW
    /* No half-bank or physical wrap is possible inside a 32 KiB
     * interval. The pager still owns any smaller cache-page split. */
    if ((g->r[14] & 32767u) != 32767u) {
        uint16_t word;
#if GSU_PAGED_MAP && SNESRECOMP_ROM_WORD_ACCESS
        if (g->read == paged_read && g->rombr < 0x60) {
            word = sr_platform_rom_read16(paged_offset(g));
        } else
#endif
        {
            if (g->read != cart_read_rom_at) goto separate;
            const Cart *cart = g->context;
            uint32_t pos = linear_offset(g);
            if (!cart || pos + 1u >= cart->romSize) goto separate;
            if (cart->rom) {
                word = cart->rom[pos] | ((uint16_t)cart->rom[pos + 1u] << 8);
            } else {
#if SNESRECOMP_ROM_PAGING && SNESRECOMP_ROM_WORD_ACCESS
                word = sr_platform_rom_read16(pos);
#else
                goto separate;
#endif
            }
        }
        /* There is no observer between bytes on the word path. */
        ++g->r[14];
        g->romdr = (uint8_t)(word >> 8);
        if (updates & SR_GSU_PAIR_FINAL_SZ) fx_sz(g, g->r[14]);
        if (updates & SR_GSU_PAIR_MERGE_HIGH)
            return (g->r[dst] & 255u) | ((word & 255u) << 8);
        return word;
    }
separate:
#endif
    /* Preserve both reads and intervening state for an observing reader,
     * shadow verification, a half-bank mirror, or a short mapping. */
    g->romdr = sr_gsu_linear_rom(g);
    if (updates & SR_GSU_PAIR_FIRST_INC_DEC) fx_sz(g, g->r[14]);
    if (updates & SR_GSU_PAIR_MERGE_HIGH)
        g->r[dst] = (g->r[dst] & 255u) | ((uint16_t)g->romdr << 8);
    else
        g->r[dst] = g->romdr;
    ++g->r[14];
    g->romdr = sr_gsu_linear_rom(g);
    if (updates & SR_GSU_PAIR_FINAL_SZ) fx_sz(g, g->r[14]);
    if (updates & SR_GSU_PAIR_MERGE_HIGH) return g->r[dst];
    return g->r[dst] | ((uint16_t)g->romdr << 8);
}

void sr_gsu_latch_rom(SrGsu *g) {
    if (g->rombr >= 0x60) {
        fault(g, SR_GSU_BAD_BANK);
        return;
    }
    g->romdr = sr_gsu_linear_rom(g);
}

static void launch(SrGsu *g) {
    g->sfr |= SR_GSU_GO;
    g->pc = ((uint32_t)g->pbr << 16) | g->r[15];
    g->jump = false;
    g->starting = true;
}

unsigned sr_gsu_step(SrGsu *g, unsigned budget) {
    if (!budget || !g || g->fault || !(g->sfr & SR_GSU_GO) ||
        !(g->scmr & SR_GSU_RON)) return 0;
    if (g->starting) {
        SR_GSU_ACCOUNT(g, g->pc, SR_GSU_WORK_LAUNCH, 0);
        g->starting = false;
        ++g->r[15];
    }
    unsigned n = g->program->run(g, budget);
    g->instructions += n;
    return n;
}

void sr_gsu_stop(SrGsu *g) {
    g->sfr &= ~SR_GSU_GO;
    if (!(g->cfgr & 0x80)) {
        g->sfr |= SR_GSU_IRQ;
        if (g->irq) g->irq(g->irq_context, true);
    }
}

bool sr_gsu_maps(uint8_t bank, uint16_t addr) {
    bank &= 127;
    return bank == 0x70 || bank == 0x71 ||
           (bank < 0x40 && ((addr >= 0x3000 && addr <= 0x32ff) ||
                            (addr >= 0x6000 && addr < 0x8000)));
}

bool sr_gsu_rom_owned(const SrGsu *g) {
    return (g->sfr & SR_GSU_GO) && (g->scmr & SR_GSU_RON);
}

uint8_t sr_gsu_blocked_rom(uint16_t addr) {
    return addr & 1 ? 1 : addr & 2 ? 0 : addr & 12;
}

/* Only expose a contiguous span when the entire transfer is on this side
 * of both the bus ownership boundary and a physical mirror boundary. */
const uint8_t *sr_gsu_ram_span(SrGsu *g, uint8_t bank, uint16_t addr, uint32_t bytes) {
    if (!g || !bytes || ((g->sfr & SR_GSU_GO) && (g->scmr & SR_GSU_RAN)))
        return NULL;
    uint32_t offset;
    bank &= 127;
    if (bank < 0x40 && addr >= 0x6000 && addr < 0x8000 && bytes <= 0x8000u-addr)
        offset = addr - 0x6000u;
    else if ((bank == 0x70 || bank == 0x71) && bytes <= 65536u-addr)
        offset = ((bank & 1u)*65536 + addr) & (g->ram_size-1);
    else return NULL;
    return bytes <= g->ram_size-offset ? g->ram + offset : NULL;
}

uint8_t sr_gsu_read(SrGsu *g, uint8_t bank, uint16_t a) {
    if (!sr_gsu_maps(bank, a)) return 0;
    if ((bank & 127) >= 0x70 || a >= 0x6000) {
        const uint8_t *p = sr_gsu_ram_span(g, bank, a, 1);
        return p ? *p : 0;
    }
    if (a < 0x3020) return (uint8_t)(g->r[(a-0x3000)/2] >> (8*(a&1)));
    switch (a) {
    case 0x3030: return (uint8_t)g->sfr;
    case 0x3031: {
        uint8_t high = (uint8_t)(g->sfr >> 8);
        g->sfr &= ~SR_GSU_IRQ;
        if (g->irq) g->irq(g->irq_context, false);
        return high;
    }
    case 0x3034: return g->pbr;
    case 0x3036: return g->rombr;
    case 0x303b: return 4;
    case 0x303c: return g->rambr;
    case 0x303e: return (uint8_t)g->cbr;
    case 0x303f: return g->cbr >> 8;
    default: return 0;
    }
}

void sr_gsu_write(SrGsu *g, uint8_t bank, uint16_t a, uint8_t data) {
    if (!sr_gsu_maps(bank, a)) return;
    if ((bank & 127) >= 0x70 || a >= 0x6000) {
        const uint8_t *p = sr_gsu_ram_span(g, bank, a, 1);
        if (!p) return;
        const uint32_t at = (uint32_t)(p - g->ram);
        g->ram[at] = data;
        if (g->ram_watch && at >= g->ram_watch) g->ram_stored = true;
        return;
    }
    if (a >= 0x3100) {
        fault(g, SR_GSU_CACHE_WRITE);
        return;
    }
    if (a < 0x3020) {
        unsigned i = (a-0x3000)/2, shift = 8*(a&1);
        g->r[i] = (g->r[i] & ~(255u << shift)) | (data << shift);
        if (i == 14) sr_gsu_latch_rom(g);
        if (a == 0x301f) launch(g);
        return;
    }
    switch (a) {
    case 0x3030: {
        bool active = (g->sfr & SR_GSU_GO) != 0;
        g->sfr = (g->sfr & 0xff00) | (data & 0x7e);
        if (active && !(g->sfr & SR_GSU_GO)) g->cbr = 0;
        if (!active && (g->sfr & SR_GSU_GO)) launch(g);
        break;
    }
    case 0x3031: g->sfr = (g->sfr & 255) | ((data & 0x9f) << 8); break;
    case 0x3033: g->bramr = data & 1; break;
    case 0x3034: g->pbr = data & 127; break;
    case 0x3037: g->cfgr = data; break;
    case 0x3038: g->scbr = data; break;
    case 0x3039: g->clsr = data & 1; break;
    case 0x303a: g->scmr = data; break;
    }
}
