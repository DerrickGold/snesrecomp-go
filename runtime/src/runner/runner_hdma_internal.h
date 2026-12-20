/* Shared scanline implementation. Kept separate so storage/observer combinations
 * can be checked against the byte writer without a game or platform renderer. */
#ifndef SNESRECOMP_RUNNER_HDMA_INTERNAL_H
#define SNESRECOMP_RUNNER_HDMA_INTERNAL_H
#include "runner_internal.h"
#include "snesrecomp/platform_hooks.h"
#include "snesrecomp/game/runtime_constants.h"
#include "snes/cart.h"
#include "snes/cart_map_internal.h"
#include "snes/dma.h"
#include "snes/ppu.h"
#include "snes/snes.h"
#include <string.h>
#ifdef SNESRECOMP_HDMA_STATS
extern unsigned long long g_sr_hdma_stats[256];
#endif
typedef enum HdmaSpace { HDMA_NONE, HDMA_WRAM, HDMA_ROM, HDMA_CHIP } HdmaSpace;

typedef struct HdmaCursor {
    HdmaSpace space;
    uint32_t offset;
#if !SNESRECOMP_ROM_PAGING
    const uint8_t *resident;
    uint32_t size;
#endif
} HdmaCursor;

typedef struct PpuScanoutHdma {
    struct PpuScanoutHdma *next;
    HdmaCursor table;
    HdmaCursor indirect;
    uint8_t repeat_count;
    uint8_t mode;
    uint8_t b_address;
    uint8_t indirect_bank;
#if SNESRECOMP_HDMA_CLOCKS
    uint8_t clock_descriptor, clock_line, clock_shortfall, clock_single;
#endif
} PpuScanoutHdma;

/* Resident sources can keep their host base for the lifetime of scanout.
 * Paged ROM cursors instead keep only the physical offset. */
static inline HdmaCursor scanout_hdma_source(HdmaSpace space, uint32_t offset,
                                            const uint8_t *base, uint32_t size) {
    return (HdmaCursor){space, offset
#if !SNESRECOMP_ROM_PAGING
        , base, size
#endif
    };
}

static HdmaCursor scanout_hdma_cursor(const Snes *snes, uint32_t address) {
    const uint8_t bank = (uint8_t)(address >> 16);
    const uint16_t offset = (uint16_t)address;
    if (snes == NULL) return (HdmaCursor){0};
    if (snes->ram != NULL) {
        if (bank == 0x7eu || bank == 0x7fu)
            return scanout_hdma_source(HDMA_WRAM, ((uint32_t)(bank & 1u) << 16) + offset,
                                       snes->ram, kSnesWramSize);
        if ((bank < 0x40u || (bank >= 0x80u && bank < 0xc0u)) &&
            offset < 0x2000u)
            return scanout_hdma_source(HDMA_WRAM, offset, snes->ram, kSnesWramSize);
    }
    if (snes->cart == NULL || snes->cart->romSize == 0u)
        return (HdmaCursor){0};
#if SNESRECOMP_SUPERFX
    /* Either CPU grant can change between lines. Keep the bus address,
     * including for ROM, and resolve it again at the next transfer. */
    if (snes->cart->chip == SR_CART_CHIP_SUPERFX)
        return scanout_hdma_source(HDMA_CHIP, address, NULL, 0u);
#endif
    if (cart_chip_window(snes->cart, bank, offset))
        return scanout_hdma_source(HDMA_CHIP, address, NULL, 0u);
    SrCartAddress mapped = sr_cart_map_read_inline(
        (SrCartMapping)snes->cart->type, bank, offset,
        snes->cart->romSize, 0u);
    if (mapped.region != SR_CART_REGION_ROM) {
        mapped = sr_cart_map_read_inline(
            SR_CART_MAPPING_LOROM, bank, (uint16_t)(offset | 0x8000u),
            snes->cart->romSize, 0u);
    }
    return mapped.region == SR_CART_REGION_ROM
        ? scanout_hdma_source(HDMA_ROM, mapped.offset, snes->cart->rom, snes->cart->romSize)
        : (HdmaCursor){0};
}

/* Physical cursors keep a stream linear across ROM pages and WRAM halves.
 * No cache pointer survives a guest register callback or a coroutine yield. */
static inline bool scanout_hdma_read(const Snes *snes, HdmaCursor *cursor, uint8_t *value) {
#if SNESRECOMP_ROM_PAGING
    if (cursor->space == HDMA_WRAM && cursor->offset < kSnesWramSize) {
        *value = snes->ram[cursor->offset++];
        return true;
    }
    if (cursor->space == HDMA_ROM && cursor->offset < snes->cart->romSize) {
        if (snes->cart->rom != NULL) {
            *value = snes->cart->rom[cursor->offset++];
            return true;
        }
        *value = sr_platform_rom_read8(cursor->offset++);
        return true;
    }
#else
    if (cursor->resident && cursor->offset < cursor->size) {
        *value = cursor->resident[cursor->offset++];
        return true;
    }
#endif
    if (cursor->space == HDMA_CHIP) {
        const uint32_t address = cursor->offset;
        *value = cart_read(snes->cart, (uint8_t)(address >> 16), (uint16_t)address);
        cursor->offset = (address & 0xff0000u) | (uint16_t)(address + 1u);
        return true;
    }
    return false;
}

/* The next `length` bytes of a stream as memory, when all of them are in WRAM
 * or in a ROM image held whole. The pointer is good for this transfer only:
 * WRAM and the image do not move, but a paged ROM has no such span, and a
 * stream that ends inside the transfer must stop at the byte it ends on. */
static inline const uint8_t *scanout_hdma_span(const Snes *snes, const HdmaCursor *cursor,
                                              unsigned length) {
#if SNESRECOMP_SUPERFX
    /* A bank wrap or an observer needs the ordered byte path. */
    if (cursor->space == HDMA_CHIP && snes->cart->gsu &&
        (uint16_t)cursor->offset + length < 0x10000u &&
        !sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS | SR_EVENT_MASK_MEMORY_WRITE))
        return sr_gsu_ram_span(snes->cart->gsu, (uint8_t)(cursor->offset >> 16),
                               (uint16_t)cursor->offset, length);
#endif
#if SNESRECOMP_ROM_PAGING
    if (cursor->space == HDMA_WRAM) {
        return cursor->offset + length <= kSnesWramSize ? snes->ram + cursor->offset : NULL;
    }
    if (cursor->space == HDMA_ROM && snes->cart->rom != NULL &&
        cursor->offset + length <= snes->cart->romSize)
        return snes->cart->rom + cursor->offset;
    return NULL;
#else
    return cursor->resident && cursor->offset + length <= cursor->size
        ? cursor->resident + cursor->offset : NULL;
#endif
}

#if SNESRECOMP_HDMA_WORD_WRITES && !defined(SNESRECOMP_PPUW_STATS)
enum { kHdmaWindowPair = 0x08u, kHdmaBg2ScrollPair = 0x10u, kHdmaCgramPair = 0x20u };
#endif
enum { kHdmaIndirect = 0x40u, kHdmaMode7Pairs = 0x80u };
static const uint8_t hdma_lengths[8] = {1, 2, 2, 4, 4, 4, 2, 4};

#if SNESRECOMP_HDMA_CLOCKS
/* Only the descriptor loader and the end of scanout need to settle a run.
 * Fast repeats and matrix spans already retire rows in repeat_count. */
static uint16_t hdma_clocks[SR_PPU_NATIVE_HEIGHT + 1u];
static uint16_t hdma_setup_clocks;
/* Requested, and in force for the current scanout. */
static bool hdma_clocks_hold, hdma_clocks_held;

static void scanout_clock_begin(void) {
    hdma_clocks_held = hdma_clocks_hold;
    hdma_setup_clocks = 0;
    if (!hdma_clocks_held) memset(hdma_clocks, 0, sizeof hdma_clocks);
}

static void scanout_clock_settle(PpuScanoutHdma *channel) {
    const unsigned descriptor = channel->clock_descriptor;
    if (!descriptor || hdma_clocks_held) return;
    channel->clock_descriptor = 0;
    const unsigned count = (descriptor & 127u) ? descriptor & 127u : 128u;
    const unsigned remaining = channel->repeat_count & 127u;
    const unsigned start = channel->clock_line;
    if (remaining >= count || start > SR_PPU_NATIVE_HEIGHT) return;
    unsigned end = start + count - remaining;
    if (end > SR_PPU_NATIVE_HEIGHT + 1u) end = SR_PPU_NATIVE_HEIGHT + 1u;
    channel->clock_line = (uint8_t)end;

    const unsigned payload = 8u * hdma_lengths[channel->mode & 7u];
    for (unsigned line = start; line < end; ++line) {
        /* One sync per occupied line, then a slot per channel and byte.
         * $80 decrements to $7f after the first transfer, leaving idle rows. */
        unsigned cost = hdma_clocks[line] ? 8u : 26u;
        if (line == start || descriptor > 128u) cost += payload;
        hdma_clocks[line] += cost;
    }
    hdma_clocks[end - 1u] -= 8u * channel->clock_shortfall;
    if ((channel->mode & kHdmaIndirect) && !channel->clock_shortfall && end - start == count)
        hdma_clocks[end - 1u] += 16u;
}

/* At reload there are no remaining rows. Both $01 and $81 transferred
 * exactly one row, including the pointer fetch on an indirect channel.
 * Share its 18-clock sync with any channels already charged on the row.
 * End-of-scanout, short reads and longer runs use the full accounting. */
static inline void scanout_clock_reload(PpuScanoutHdma *channel) {
    if (hdma_clocks_held) return;
    const unsigned line = channel->clock_line;
    if ((channel->clock_descriptor & 127u) == 1u && !channel->clock_shortfall &&
        line <= SR_PPU_NATIVE_HEIGHT) {
        const unsigned prior = hdma_clocks[line];
        hdma_clocks[line] = (prior ? prior : 18u) + channel->clock_single;
        channel->clock_descriptor = 0;
        ++channel->clock_line;
    } else {
        scanout_clock_settle(channel);
    }
}

static void scanout_clock_finish(PpuScanoutHdma *channels) {
    if (hdma_clocks_held) return;
    for (unsigned i = 0; i < SR_DMA_CHANNEL_COUNT; ++i)
        scanout_clock_settle(&channels[i]);
    hdma_clocks[0] += hdma_setup_clocks;
}
#endif

static void scanout_hdma_init(
        const Snes *snes, PpuScanoutHdma *scanout,
        const DmaChannel *channel) {
    if (scanout == NULL || channel == NULL) return;
    memset(scanout, 0, sizeof(*scanout));
    if (!channel->hdmaActive) return;
#if SNESRECOMP_HDMA_CLOCKS
    if (!hdma_setup_clocks) hdma_setup_clocks = 18u;
    const unsigned slot = channel->indirect ? 24u : 8u;
    hdma_setup_clocks += slot;
    scanout->clock_single = (uint8_t)(slot + 8u * hdma_lengths[channel->mode & 7u]);
#endif
    scanout->table = scanout_hdma_cursor(
        snes, ((uint32_t)channel->aBank << 16) | channel->aAdr);
    scanout->mode = (uint8_t)((channel->mode & 7u) |
        (channel->indirect ? kHdmaIndirect : 0u));
#if SNESRECOMP_HDMA_WORD_WRITES && !defined(SNESRECOMP_PPUW_STATS)
    if (channel->mode == 1u && (channel->bAdr == 0x26u || channel->bAdr == 0x28u))
        scanout->mode |= kHdmaWindowPair;
    if ((channel->mode & 3u) == 2u && channel->bAdr == 0x0fu)
        scanout->mode |= kHdmaBg2ScrollPair;
    if ((channel->mode & 3u) == 3u && channel->bAdr == 0x21u)
        scanout->mode |= kHdmaCgramPair;
#endif
#if SNESRECOMP_HDMA_WORD_WRITES
    /* Modes 2/6 repeat the same register twice, while modes 3/7 also
     * repeat its successor. They must both be Mode 7 word registers. */
    if ((channel->mode & 2u) && channel->bAdr >= 0x1bu &&
        channel->bAdr + (channel->mode & 1u) <= 0x20u)
        scanout->mode |= kHdmaMode7Pairs;
#endif
    scanout->b_address = channel->bAdr;
    scanout->indirect_bank = channel->indBank;
}

/* Folded into each of the two line loops that call it: up to eight calls a
 * line would otherwise each save and restore the loop's registers. */
#if defined(__GNUC__) || defined(__clang__)
__attribute__((always_inline))
#endif
static inline void scanout_hdma_line(Snes *snes, PpuScanoutHdma *channel) {
    static const uint8_t offsets[8][4] = {
        {0, 0, 0, 0}, {0, 1, 0, 1}, {0, 0, 0, 0}, {0, 0, 1, 1},
        {0, 1, 2, 3}, {0, 1, 0, 1}, {0, 0, 0, 0}, {0, 0, 1, 1},
    };
    bool transfer = false;
    uint8_t mode;
    uint8_t index;
    if (snes->ppu == NULL) return;
    mode = channel->mode & 7u;
    if ((channel->repeat_count & 0x7fu) == 0u) {
#if SNESRECOMP_HDMA_CLOCKS
        scanout_clock_reload(channel);
#endif
        if (!scanout_hdma_read(snes, &channel->table, &channel->repeat_count) ||
            channel->repeat_count == 0u) {
            channel->table.space = HDMA_NONE;
            return;
        }
        if ((channel->mode & kHdmaIndirect) != 0u) {
            uint8_t low, high;
            if (!scanout_hdma_read(snes, &channel->table, &low) ||
                !scanout_hdma_read(snes, &channel->table, &high)) {
                channel->table.space = HDMA_NONE;
                return;
            }
            channel->indirect = scanout_hdma_cursor(
                snes, ((uint32_t)channel->indirect_bank << 16) |
                    ((uint32_t)high << 8) | low);
        }
#if SNESRECOMP_HDMA_CLOCKS
        channel->clock_descriptor = channel->repeat_count;
#endif
        transfer = true;
    }
    if (transfer || (channel->repeat_count & 0x80u) != 0u) {
        HdmaCursor *const source = (channel->mode & kHdmaIndirect) != 0u
            ? &channel->indirect : &channel->table;
        const unsigned length = hdma_lengths[mode];
        const uint8_t *bytes = scanout_hdma_span(snes, source, length);
#if SNESRECOMP_ROM_PAGING
        uint8_t buffered[4];
        if (bytes == NULL && source->space == HDMA_ROM &&
            source->offset + length <= snes->cart->romSize &&
            !sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS |
                                     SR_EVENT_MASK_MEMORY_WRITE)) {
            /* Own the bytes across writes. A short stream or an observer
             * uses the byte-at-a-time path, which interleaves reads and writes. */
            if (length == 1u)
                buffered[0] = sr_platform_rom_read8(source->offset);
            else
                sr_platform_rom_copy(source->offset, buffered, length);
            bytes = buffered;
        }
#endif
        if (bytes != NULL) {
#if SNESRECOMP_HDMA_WORD_WRITES && !defined(SNESRECOMP_PPUW_STATS)
            /* Mode 1 can set both bounds of a window. Preserve both
             * generation changes, including repeats of just one bound.
             * Modes 2/6 write BG2HOFS twice. Modes 3/7 write CGADD twice
             * and then commit one color. Their intermediate latch states
             * are observable only through the byte-level writer. */
            if ((channel->mode & (kHdmaWindowPair | kHdmaBg2ScrollPair | kHdmaCgramPair)) != 0u &&
                !sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS |
                                         SR_EVENT_MASK_MEMORY_WRITE)) {
                Ppu *const ppu = snes->ppu;
                if ((channel->mode & kHdmaBg2ScrollPair) != 0u) {
                    const uint16_t x = (uint16_t)(((uint16_t)bytes[1] << 8 | bytes[0]) & 0x3ffu);
#if defined(SNESRECOMP_PLATFORM_HOOKS) && SNESRECOMP_HDMA_REPEAT_FAST
                    if (ppu->hScroll[1] == x) g_sr_ppu_repeated_scroll_writes += 2u;
#endif
                    ppu->hScroll[1] = x;
                    ppu->scrollPrev = ppu->scrollPrev2 = bytes[1];
#if defined(SNESRECOMP_PLATFORM_HOOKS)
                    g_sr_ppu_reg_gen += 2u;
#endif
#ifdef SNESRECOMP_HDMA_STATS
                    g_sr_hdma_stats[0x0f] += 2u;
#endif
                } else if (channel->mode & kHdmaWindowPair) {
                    const bool first = channel->b_address == 0x26u;
                    uint8_t *left = first ? &ppu->window1left : &ppu->window2left;
                    uint8_t *right = first ? &ppu->window1right : &ppu->window2right;
                    const uint8_t lo = bytes[0], hi = bytes[1];
#if defined(SNESRECOMP_PLATFORM_HOOKS)
                    g_sr_ppu_window_gen += 2u;
#if SNESRECOMP_HDMA_REPEAT_FAST
                    g_sr_ppu_repeated_window_writes += (*left == lo) + (*right == hi);
#endif
#endif
                    *left = lo;
                    *right = hi;
#ifdef SNESRECOMP_HDMA_STATS
                    ++g_sr_hdma_stats[channel->b_address];
                    ++g_sr_hdma_stats[channel->b_address + 1u];
#endif
                } else {
                    ppu_hdmaWriteCgram(ppu, bytes[1], bytes[2], bytes[3]);
#ifdef SNESRECOMP_HDMA_STATS
                    g_sr_hdma_stats[0x21] += 2u;
                    g_sr_hdma_stats[0x22] += 2u;
#endif
                }
                source->offset += length;
                --channel->repeat_count;
                return;
            }
#endif
            /* The whole transfer lies in memory that can be addressed directly.
             * Same bytes, same registers, same order as the loop below, with the
             * cursor advanced once and the channel's fields read once. */
            Ppu *const ppu = snes->ppu;
            const unsigned base = 0x2100u + channel->b_address;
            const uint8_t *const offset = offsets[mode];
            /* Subscriptions change only inside a callback, and a line register's
             * store makes none: read the mask again after anything that can. */
            bool observed = sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS);
#if SNESRECOMP_HDMA_WORD_WRITES
            if ((channel->mode & kHdmaMode7Pairs) && !observed) {
                const unsigned matrix = channel->b_address - 0x1bu;
                ppu_writeMode7Pair(ppu, matrix, bytes[0], bytes[1]);
#ifdef SNESRECOMP_HDMA_STATS
                g_sr_hdma_stats[channel->b_address] += 2;
#endif
                if (length == 4u) {
                    ppu_writeMode7Pair(ppu, matrix + 1u, bytes[2], bytes[3]);
#ifdef SNESRECOMP_HDMA_STATS
                    g_sr_hdma_stats[channel->b_address + 1u] += 2;
#endif
                }
            } else
#endif
            for (index = 0u; index < length; ++index) {
                const uint16_t reg = (uint16_t)(base + offset[index]);
                const uint8_t value = bytes[index];
#ifdef SNESRECOMP_HDMA_STATS
                ++g_sr_hdma_stats[reg & 0xffu];
#endif
                if (!ppu_writeLineRegister(ppu, (uint8_t)reg, value)) {
                    ppu_write(ppu, (uint8_t)reg, value);
                    observed = sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS);
                }
                if (observed) {
                    sr_runner_emit_register_access(
                        snes, true, reg, value, 1u);
                    observed = sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS);
                }
            }
            source->offset += length;
            --channel->repeat_count;
            return;
        }
        for (index = 0u; index < length; ++index) {
            const uint16_t reg = (uint16_t)(
                0x2100u + channel->b_address + offsets[mode][index]);
            uint8_t value;
            if (!scanout_hdma_read(snes, source, &value)) {
#if SNESRECOMP_HDMA_CLOCKS
                channel->clock_shortfall = (uint8_t)(length - index);
#endif
                channel->table.space = HDMA_NONE;
                break;
            }
#ifdef SNESRECOMP_HDMA_STATS
            ++g_sr_hdma_stats[reg & 0xffu];
#endif
            if (!ppu_writeLineRegister(snes->ppu, (uint8_t)reg, value))
                ppu_write(snes->ppu, (uint8_t)reg, value);
            if (sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS)) {
                sr_runner_emit_register_access(
                    snes, true, reg, value, 1u);
            }
        }
    }
    --channel->repeat_count;
}

/* Follow the frame's active channels in hardware order. Unlink a channel
 * when its table terminates or a transfer runs out of source bytes. The
 * original array remains available for scanline observers. */
#if defined(__GNUC__) || defined(__clang__)
__attribute__((always_inline))
#endif
static inline void scanout_active_hdma_line(Snes *snes, PpuScanoutHdma **head) {
    PpuScanoutHdma **link = head;
    PpuScanoutHdma *channel;
    while ((channel = *link) != NULL) {
        /* Reuse the descriptor on subsequent lines. Count 0x80 needs
         * the normal descriptor fetch, as do exhausted channels. */
#if SNESRECOMP_HDMA_REPEAT_FAST && SNESRECOMP_HDMA_WORD_WRITES && \
    !defined(SNESRECOMP_HDMA_STATS) && !defined(SNESRECOMP_PPUW_STATS)
        const uint8_t count = channel->repeat_count;
        if (count != 0u && count < 128u && snes->ppu != NULL) {
            --channel->repeat_count;
            link = &channel->next;
            continue;
        }
        if (count > 128u && (channel->mode & kHdmaMode7Pairs) &&
            !sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS) && snes->ppu != NULL) {
            HdmaCursor *src = channel->mode & kHdmaIndirect ? &channel->indirect : &channel->table;
            const unsigned n = (channel->mode & 1u) ? 4u : 2u;
#if SNESRECOMP_ROM_PAGING && SNESRECOMP_ROM_WORD_ACCESS
            /* A window or colour change can split an otherwise contiguous
             * matrix span. Consume just this row, including page crossings. */
            if (n == 2u && src->space == HDMA_ROM && snes->cart && !snes->cart->rom &&
                src->offset < snes->cart->romSize && snes->cart->romSize - src->offset >= 2u &&
                !sr_runner_event_enabled(SR_EVENT_MASK_MEMORY_WRITE)) {
                uint16_t word = sr_platform_rom_read16(src->offset);
                ppu_writeMode7Pair(snes->ppu, channel->b_address - 0x1bu,
                                   (uint8_t)word, (uint8_t)(word >> 8));
                src->offset += 2u;
                --channel->repeat_count;
                link = &channel->next;
                continue;
            }
#endif
            if (snes->ram && src->space == HDMA_WRAM && src->offset <= kSnesWramSize - n) {
                const uint8_t *bytes = snes->ram + src->offset;
                unsigned index = channel->b_address - 0x1bu;
                ppu_writeMode7Pair(snes->ppu, index, bytes[0], bytes[1]);
                if (n == 4u) ppu_writeMode7Pair(snes->ppu, index + 1u, bytes[2], bytes[3]);
                src->offset += n;
                --channel->repeat_count;
                link = &channel->next;
                continue;
            }
        }
#endif
        scanout_hdma_line(snes, channel);
        if (channel->table.space == HDMA_NONE)
            *link = channel->next;
        else
            link = &channel->next;
    }
}

#if SNESRECOMP_HDMA_STABLE_SPANS && defined(SNESRECOMP_PLATFORM_HOOKS) && \
    SNESRECOMP_HDMA_REPEAT_FAST && SNESRECOMP_HDMA_WORD_WRITES && \
    !defined(SNESRECOMP_HDMA_STATS) && !defined(SNESRECOMP_PPUW_STATS)
#define SR_HDMA_HAS_STABLE_SPANS 1
/* A direct WRAM stream can spell the same pair with a fresh $01 or $81
 * descriptor every row. Prove that every transfer in channel order is a
 * no-op on the current registers AND latches. The line sink can then draw
 * from a constant PPU image. Never look past the caller's next IRQ. */
static unsigned scanout_stable_span(Snes *snes, PpuScanoutHdma *head,
                                     int line, unsigned limit) {
    const Ppu *ppu = snes->ppu;
    if (limit < 2 || !g_sr_ppu_scanout_span || !snes->ram || !ppu ||
        sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS | SR_EVENT_MASK_MEMORY_WRITE))
        return 0;
    unsigned rows = limit < 127u ? limit : 127u;
    for (const PpuScanoutHdma *p = head; p; p = p->next) {
        if (p->repeat_count & 127u) {
            /* A low repeat count is a wait, with no data transfer. */
            if (p->repeat_count >= 128u || p->repeat_count == 1u) return 0;
            if (rows > p->repeat_count) rows = p->repeat_count;
            continue;
        }
        if (p->table.space != HDMA_WRAM || (p->mode & kHdmaIndirect) ||
            p->table.offset > kSnesWramSize - 6u) return 0;
#if !SNESRECOMP_ROM_PAGING
        if (p->table.resident != snes->ram || p->table.size != kSnesWramSize) return 0;
#endif
        uint8_t lo, hi;
        if (p->mode & kHdmaBg2ScrollPair) {
            lo = (uint8_t)ppu->hScroll[1];
            hi = ppu->scrollPrev;
            if (hi != ppu->scrollPrev2 || (hi & 3u) != (ppu->hScroll[1] >> 8)) return 0;
        } else if (p->mode & kHdmaWindowPair) {
            const bool first = p->b_address == 0x26u;
            lo = first ? ppu->window1left : ppu->window2left;
            hi = first ? ppu->window1right : ppu->window2right;
        } else return 0;

        const unsigned available = kSnesWramSize - p->table.offset;
        if (3u * rows > available) rows = available / 3u;
        const uint8_t *v = snes->ram + p->table.offset;
        unsigned n = 0;
        while (n < rows && (v[0] & 127u) == 1u && v[1] == lo && v[2] == hi) {
            ++n;
            v += 3;
        }
        if (n < 2) return 0;
        rows = n;
    }

    static const uint8_t *const unchanged[4] = {NULL};
    if (!g_sr_ppu_scanout_span(ppu, line, rows, unchanged)) return 0;
    for (PpuScanoutHdma *p = head; p; p = p->next) {
        if (p->repeat_count & 127u) {
            p->repeat_count -= rows;
            continue;
        }
#if SNESRECOMP_HDMA_CLOCKS
        /* Each direct one-line descriptor charges exactly one slot and
         * one payload. Settle the prefix as one repeating descriptor,
         * leaving the real final row pending as in the scalar walker. */
        scanout_clock_reload(p);
        p->clock_descriptor = (uint8_t)(128u | (rows - 1u));
        scanout_clock_settle(p);
#endif
        p->table.offset += rows * 3u;
        const uint8_t last = snes->ram[p->table.offset - 3u];
        p->repeat_count = last - 1u;
#if SNESRECOMP_HDMA_CLOCKS
        p->clock_descriptor = last;
#endif
        if (p->mode & kHdmaBg2ScrollPair) {
            g_sr_ppu_reg_gen += rows * 2u;
            g_sr_ppu_repeated_scroll_writes += rows * 2u;
        } else {
            g_sr_ppu_window_gen += rows * 2u;
            g_sr_ppu_repeated_window_writes += rows * 2u;
        }
    }
    return rows;
}
#endif

#if SNESRECOMP_HDMA_MATRIX_PLAN && SNESRECOMP_HDMA_REPEAT_FAST && \
    SNESRECOMP_HDMA_WORD_WRITES && !defined(SNESRECOMP_HDMA_STATS) && \
    !defined(SNESRECOMP_PPUW_STATS)
#define SR_HDMA_HAS_MATRIX_PLAN 1
/* The four matrix streams share 256 bytes of scratch, whether they need
 * to own a paged ROM source or split interleaved WRAM words. */
enum { kHdmaScratchRows = 32 };
/* Only for the hardware line sink, whose channel array is private. A plan
 * describes repeat rows with no descriptor reload or register observer.
 * Only the synchronous span sink can consume ROM. The per-line path
 * must re-read live WRAM for each row. */
typedef struct {
    struct {
        HdmaCursor *src;
        uint8_t matrix, bytes;
    } channel[SR_DMA_CHANNEL_COUNT];
    unsigned channels, remaining, consumed;
    HdmaCursor *windows;  /* optional four consecutive window bounds */
} HdmaMatrixPlan;

static bool scanout_matrix_plan(PpuScanoutHdma *head, HdmaMatrixPlan *plan,
                                const Snes *span_snes) {
    unsigned rows = 127, channels = 0;
    HdmaCursor *windows = NULL;
    for (PpuScanoutHdma *p = head; p; p = p->next) {
        const unsigned left = p->repeat_count & 127u;
        if (left < 2u) return false;
        if (left < rows) rows = left;
        if (p->repeat_count < 128u) continue;
        /* A Mode 4 write to WH0..WH3 is independent of the matrix
         * latch, but each row needs its own window state at capture.
         * Keep the line sink and amortize only descriptor validation. */
        if (span_snes && (p->mode & 7u) == 4u && p->b_address == 0x26u) {
            if (windows) return false;
            windows = p->mode & kHdmaIndirect ? &p->indirect : &p->table;
            if (windows->space != HDMA_WRAM || windows->offset > kSnesWramSize - 4u * rows)
                return false;
            continue;
        }
        const unsigned second = p->mode & 1u;
        if (!(p->mode & kHdmaMode7Pairs) || p->b_address < 0x1bu ||
            p->b_address + second > 0x1eu) return false;
        HdmaCursor *src = p->mode & kHdmaIndirect ? &p->indirect : &p->table;
        /* A mode 3/7 row has two adjacent matrix words on one cursor.
         * Only the synchronous span sink can consume this layout. */
        if (second) {
            if (!span_snes || src->space != HDMA_WRAM) return false;
            if (rows > kHdmaScratchRows) rows = kHdmaScratchRows;
        }
        const unsigned bytes = second ? 4u : 2u;
        if (src->space == HDMA_WRAM) {
            if (src->offset > kSnesWramSize - bytes * rows) return false;
        } else {
            if (!span_snes || src->space != HDMA_ROM || !span_snes->cart) return false;
            const uint32_t size = span_snes->cart->romSize;
            if (src->offset >= size || size - src->offset < 2u * rows) return false;
#if SNESRECOMP_ROM_PAGING
            if (!span_snes->cart->rom && rows > kHdmaScratchRows) rows = kHdmaScratchRows;
#else
            if (!src->resident || src->offset >= src->size ||
                src->size - src->offset < 2u * rows) return false;
#endif
        }
        plan->channel[channels].src = src;
        plan->channel[channels].matrix = p->b_address - 0x1bu;
        plan->channel[channels++].bytes = bytes;
    }
#if !SNESRECOMP_HDMA_MATRIX_SPANS
    if (!channels) return false;
#endif
    if (windows) {
        /* The line path reads live WRAM, one matrix word per channel.
         * The span path alone owns scratch for ROM or paired words. */
        for (unsigned i = 0; i < channels; ++i)
            if (plan->channel[i].bytes != 2u || plan->channel[i].src->space != HDMA_WRAM)
                return false;
    }
    plan->windows = windows;
    plan->consumed = 0;
    plan->remaining = rows;
    plan->channels = channels;
    return true;
}

static void scanout_matrix_finish(PpuScanoutHdma *head, HdmaMatrixPlan *plan) {
    for (unsigned i = 0; i < plan->channels; ++i)
        plan->channel[i].src->offset += plan->channel[i].bytes * plan->consumed;
    if (plan->windows) plan->windows->offset += 4u * plan->consumed;
    for (PpuScanoutHdma *p = head; p; p = p->next)
        p->repeat_count -= plan->consumed;
    plan->remaining = 0;
}

/* Only the explicit span hook can consume several rows at once. A
 * register observer, a descriptor fetch, a non-matrix write or an IRQ
 * splits the run. Keep all streams in channel order for the final write,
 * including multiple channels targeting the same matrix register. */
#if defined(SNESRECOMP_PLATFORM_HOOKS) && SNESRECOMP_HDMA_MATRIX_SPANS
static unsigned scanout_matrix_span(Snes *snes, PpuScanoutHdma *head,
                                     HdmaMatrixPlan *plan, int line, unsigned limit) {
    if (limit < 2 || !g_sr_ppu_scanout_span || !snes->ram || !snes->ppu ||
        sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS | SR_EVENT_MASK_MEMORY_WRITE) ||
        !scanout_matrix_plan(head, plan, snes)) return 0;
    const uint8_t *streams[4] = {0};
    const unsigned rows = plan->remaining < limit ? plan->remaining : limit;
    if (plan->windows) {
        /* No rows captured yet. Leave a bounded plan for the line sink
         * and stop before the caller's next IRQ or final scanline. */
        plan->remaining = rows;
        return 0;
    }
    /* A page may be evicted as soon as another stream is fetched. Own
     * the paged bytes until the capture and final latch update complete. */
    uint16_t scratch[4][kHdmaScratchRows];
    for (unsigned i = 0; i < plan->channels; ++i) {
        const HdmaCursor *src = plan->channel[i].src;
        const unsigned m = plan->channel[i].matrix;
        if (src->space == HDMA_WRAM) {
            const uint8_t *v = snes->ram + src->offset;
            if (plan->channel[i].bytes == 4u) {
                /* Preserve the byte order and allow odd source addresses.
                 * Later channels can still replace either stream. */
                uint16_t *a = scratch[m], *b = scratch[m + 1];
#if defined(__GNUC__) || defined(__clang__)
                if (!((uintptr_t)v & 1u)) {
                    /* Aligned fixed-size copies compile to halfword transfers
                     * even on targets without unaligned memory operations. */
                    const uint8_t *src = __builtin_assume_aligned(v, 2);
                    for (unsigned j = 0; j < rows; ++j) {
                        memcpy(&a[j], src + 4u * j, 2);
                        memcpy(&b[j], src + 4u * j + 2, 2);
                    }
                } else
#endif
                {
                    uint8_t *lo = (uint8_t *)a, *hi = (uint8_t *)b;
                    for (unsigned j = 0; j < rows; ++j, v += 4) {
                        *lo++ = v[0]; *lo++ = v[1];
                        *hi++ = v[2]; *hi++ = v[3];
                    }
                }
                streams[m] = (const uint8_t *)a;
                streams[m + 1] = (const uint8_t *)b;
            } else {
                streams[m] = v;
            }
        } else {
#if SNESRECOMP_ROM_PAGING
            if (snes->cart->rom) streams[m] = snes->cart->rom + src->offset;
            else {
                sr_platform_rom_copy(src->offset, scratch[m], 2u * rows);
                streams[m] = (const uint8_t *)scratch[m];
            }
#else
            streams[m] = src->resident + src->offset;
#endif
        }
    }
    if (!g_sr_ppu_scanout_span(snes->ppu, line, rows, streams)) {
        plan->remaining = 0;
        return 0;
    }
    for (unsigned i = 0; i < plan->channels; ++i) {
        /* Only the last write to each matrix slot survives. The last
         * channel in transfer order also supplies the shared high latch. */
        const unsigned first = plan->channel[i].matrix;
        const unsigned end = first + plan->channel[i].bytes / 2u;
        for (unsigned m = first; m < end; ++m) {
            const uint8_t *v = streams[m] + 2u * (rows - 1);
            ppu_writeMode7Pair(snes->ppu, m, v[0], v[1]);
        }
    }
    plan->consumed = rows;
    scanout_matrix_finish(head, plan);
    return rows;
}
#endif

/* Return false before any transfer on a row requiring the ordinary
 * descriptor walker. The caller closes the plan before an IRQ or exit. */
static inline bool scanout_matrix_line(Snes *snes, PpuScanoutHdma *head,
                                        HdmaMatrixPlan *plan) {
    if (!snes->ram || !snes->ppu ||
        sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS | SR_EVENT_MASK_MEMORY_WRITE)) {
        if (plan->remaining) scanout_matrix_finish(head, plan);
        return false;
    }
    if (!plan->remaining && !scanout_matrix_plan(head, plan, NULL)) return false;
    const uint8_t *ram = snes->ram + 2u * plan->consumed;
    Ppu *ppu = snes->ppu;
    for (unsigned i = 0; i < plan->channels; ++i) {
        const uint8_t *v = ram + plan->channel[i].src->offset;
        ppu_writeMode7Pair(ppu, plan->channel[i].matrix, v[0], v[1]);
    }
    if (plan->windows) {
        const uint8_t *v = snes->ram + plan->windows->offset + 4u * plan->consumed;
        ppu_writeLineRegister(ppu, 0x26, v[0]);
        ppu_writeLineRegister(ppu, 0x27, v[1]);
        ppu_writeLineRegister(ppu, 0x28, v[2]);
        ppu_writeLineRegister(ppu, 0x29, v[3]);
    }
    ++plan->consumed;
    if (--plan->remaining == 0) scanout_matrix_finish(head, plan);
    return true;
}
#endif

#endif
