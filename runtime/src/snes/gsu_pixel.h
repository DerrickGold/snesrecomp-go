/* Pixel operations called by statically compiled Super FX code. Include once
 * from the device implementation. The caller handles flags, access grants and
 * scheduling. Only the span API increments R1 here. RPIX is the guest's
 * synchronization point.
 *
 * SNES Development Manual, Book II, sections 4.10–4.12 and 8.1
 * https://www.backoldgaming.com/data/medias/files/documents/book2.pdf#page=141
 * Compatibility reference for nibble selection and 2bpp transparency
 * https://github.com/ares-emulator/ares/blob/master/ares/sfc/coprocessor/superfx/core.cpp
 */
#pragma once

#include "snesrecomp/gsu.h"
#include <stdbool.h>
#include <stddef.h>
#include <string.h>

#ifndef SNESRECOMP_GSU_CLIP_PLOT_HEIGHT
#define SNESRECOMP_GSU_CLIP_PLOT_HEIGHT 0
#endif

enum {
    kGsuPlotZero = 1,
    kGsuDither = 2,
    kGsuSourceHigh = 4,
    kGsuFreezeHigh = 8,
    kGsuObject = 16
};

/* COLOR and GETC share the same source selection. */
void sr_gsu_color(SrGsu *g, uint8_t value) {
    if (g->por & (kGsuSourceHigh | kGsuFreezeHigh)) {
        unsigned nibble = g->por & kGsuSourceHigh ? value >> 4 : value & 15;
        value = (uint8_t)((g->colr & 0xf0u) | nibble);
    }
    g->colr = value;
}

static unsigned gsu_pixel_depth(const SrGsu *g) {
    /* Modes 0, 1, 2 and 3 select 2, 4, 4 and 8 planes. */
    return 2u << (((g->scmr & 3u) + 1u) >> 1);
}

/* A block represents one horizontal group of eight pixels. Background
 * characters are column-major. Objects use four 16x16 row-major pages.
 * SCBR selects a 1 KiB base independently of the RAM data bank. */
static unsigned gsu_pixel_row(const SrGsu *g, unsigned block, unsigned depth) {
    const unsigned column = block % 32u, y = block / 32u, row = y / 8u;
    const unsigned height = ((g->scmr & 0x20u) >> 4) | ((g->scmr & 4u) >> 2);
    unsigned tile;
    if ((g->por & kGsuObject) || height == 3u) {
        const unsigned page = (row / 16u) * 2u + column / 16u;
        tile = page * 256u + (row % 16u) * 16u + column % 16u;
    } else {
        tile = column * (16u + 4u * height) + row;
    }
    return tile * (8u * depth) + (y % 8u) * 2u;
}

static inline unsigned gsu_pixel_start(const SrGsu *g, unsigned block, unsigned depth) {
    return g->scbr * 1024u + gsu_pixel_row(g, block, depth);
}

/* The mask and first seven colors form two aligned words on common ABIs.
 * Use the byte representation of the complete slot so a copy never reads
 * past the single pending field or requires aliasing a uint32_t pointer. */
static inline uint8_t *gsu_pixel_prefix(SrGsuPixel *slot) {
    uint8_t *p = (uint8_t *)slot + offsetof(SrGsuPixel, pending);
#if defined(__GNUC__) || defined(__clang__)
    if (__alignof__(SrGsu) >= 4 && sizeof(SrGsuPixel) % 4 == 0 &&
        (offsetof(SrGsu, pixels) + offsetof(SrGsuPixel, pending)) % 4 == 0)
        return __builtin_assume_aligned(p, 4);
#endif
    return p;
}

static inline void gsu_pixel_move(SrGsu *g) {
    SrGsuPixel *front = &g->pixels[0];
    SrGsuPixel *back = &g->pixels[1];
    if (offsetof(SrGsuPixel, colors) != offsetof(SrGsuPixel, pending) + 1) {
        *back = *front;
        return;
    }
    back->block = front->block;
    memcpy(gsu_pixel_prefix(back), gsu_pixel_prefix(front), 8);
    back->colors[7] = front->colors[7];
}

/* Exchange the inverted pixel index with the plane index. These two
 * 4x4 transposes put the first pixel in the highest bit of each plane. */
static inline uint32_t gsu_planes(uint32_t left, uint32_t right) {
    uint32_t bits = ((left & 0x0f0f0f0fu) << 4) | (right & 0x0f0f0f0fu);
    uint32_t t = (bits ^ (bits >> 9)) & 0x00550055u;
    bits ^= t ^ (t << 9);
    t = (bits ^ (bits >> 18)) & 0x00003333u;
    bits ^= t ^ (t << 18);
    return (bits >> 24) | ((bits >> 8) & 0xff00u) |
           ((bits << 8) & 0xff0000u) | (bits << 24);
}

/* Caller-supplied RAM may be unaligned. Keep the byte path shared
 * rather than cloning it into the aligned loops. */
#if defined(__GNUC__) || defined(__clang__)
__attribute__((noinline))
#endif
static void gsu_plane_bytes(uint8_t *dst, unsigned depth, uint32_t bits, unsigned valid) {
    for (unsigned i = 0; i < depth; ++i) {
        const unsigned offset = (i & 2u) * 8u + (i & 1u);
        dst[offset] = (uint8_t)((dst[offset] & ~valid) | (bits & valid));
        bits >>= 8;
    }
}

#if defined(__BYTE_ORDER__) && __BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__
/* Two adjacent SNES planes share one pair of bytes. Copy through a word
 * instead of aliasing the byte buffer, and skip reads for complete rows. */
static inline void gsu_plane_pair(uint8_t *dst, uint16_t bits, unsigned valid) {
#if defined(__GNUC__) || defined(__clang__)
    dst = __builtin_assume_aligned(dst, 2);
#endif
    if (valid != 0xffu) {
        uint16_t old;
        memcpy(&old, dst, 2);
        bits = (uint16_t)(old ^ ((bits ^ old) & (valid * 0x101u)));
    }
    memcpy(dst, &bits, 2);
}
#endif

/* Masking the tile base once covers all pairs of the row, including
 * the last tile in the smallest memory mirror. */
static inline void gsu_write_planes(uint8_t *dst, unsigned depth,
                                    uint32_t bits, unsigned valid) {
#if defined(__BYTE_ORDER__) && __BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__
    if (!((uintptr_t)dst & 1u)) {
        gsu_plane_pair(dst, (uint16_t)bits, valid);
        if (depth >= 4u) gsu_plane_pair(dst + 16, (uint16_t)(bits >> 16), valid);
        return;
    }
#endif
    gsu_plane_bytes(dst, depth > 4u ? 4u : depth, bits, valid);
}

static inline uint32_t gsu_pixel_word(const uint8_t *p) {
    return p[0] | ((uint32_t)p[1] << 8) | ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}

/* Fold the transpose into one writeback function. Duplicating queue
 * rotation in the scalar and short-edge writers costs code and registers. */
#if defined(__GNUC__) || defined(__clang__)
__attribute__((always_inline))
#endif
static inline void gsu_pixel_write(SrGsu *g, SrGsuPixel *slot) {
    unsigned valid;
    uint32_t left, right;
    if (offsetof(SrGsuPixel, colors) == offsetof(SrGsuPixel, pending) + 1) {
        const uint8_t *src = gsu_pixel_prefix(slot);
        const uint32_t first = gsu_pixel_word(src);
        valid = first & 255u;
        if (!valid) return;
        const uint32_t second = gsu_pixel_word(src + 4);
        left = (first >> 8) | (second << 24);
        right = (second >> 8) | ((uint32_t)slot->colors[7] << 24);
    } else {
        valid = slot->pending;
        if (!valid) return;
        left = gsu_pixel_word(slot->colors);
        right = gsu_pixel_word(slot->colors + 4);
    }
    const unsigned depth = gsu_pixel_depth(g);
    const unsigned start = gsu_pixel_start(g, slot->block, depth);
    uint8_t *dst = g->ram + (start & (g->ram_size - 1u));
    gsu_write_planes(dst, depth, gsu_planes(left, right), valid);
    if (depth == 8)
        gsu_write_planes(dst + 32, 4, gsu_planes(left >> 4, right >> 4), valid);
}

/* On a rotation, the newer slot takes the older slot's place and its
 * pending mask transfers with it. An explicit flush leaves both in place. */
static void gsu_pixel_commit(SrGsu *g, SrGsuPixel *slot, bool rotate) {
    gsu_pixel_write(g, slot);
    if (rotate) {
        gsu_pixel_move(g);
        g->pixels[0].pending = 0;
    } else {
        slot->pending = 0;
    }
}

/* Retire the older pending block first, including when a full row is
 * revisited. Model writeback by displacement, without RAM wait cycles. */
static void gsu_pixel_rotate(SrGsu *g) {
    gsu_pixel_commit(g, &g->pixels[1], true);
}

void sr_gsu_flush_pixels(SrGsu *g) {
    gsu_pixel_commit(g, &g->pixels[1], false);
    gsu_pixel_commit(g, &g->pixels[0], false);
}

#if SNESRECOMP_GSU_CLIP_PLOT_HEIGHT
/* Optional Snes9x compatibility check. By default a background row
 * past the configured height can address a following tile column.
 * Suppress only new PLOT writes, leaving pending rows and RPIX alone. */
static inline bool gsu_clip_plot(const SrGsu *g, unsigned y) {
    const unsigned mode = ((g->scmr & 0x20u) >> 4) | ((g->scmr & 4u) >> 2);
    return !(g->por & kGsuObject) && mode != 3u && y >= 128u + 32u * mode;
}
#endif

void sr_gsu_plot(SrGsu *g) {
    const unsigned x = (uint8_t)g->r[1], y = (uint8_t)g->r[2];
#if SNESRECOMP_GSU_CLIP_PLOT_HEIGHT
    if (gsu_clip_plot(g, y)) return;
#endif
    const unsigned block = y * 32u + x / 8u;
    const bool wide = (g->scmr & 3u) == 3u;
    unsigned color = g->colr;
    /* Test the register before selecting a dither nibble. Match the
     * low-nibble test in 2bpp too, even though storage uses two bits. */
    const unsigned mask = wide && !(g->por & kGsuFreezeHigh) ? 255u : 15u;
    if (!(g->por & kGsuPlotZero) && !(color & mask)) return;
    if (!wide && (g->por & kGsuDither))
        color = ((x ^ y) & 1u) ? color >> 4 : color & 15u;
    SrGsuPixel *front = &g->pixels[0];
    if (front->block != block) {
        gsu_pixel_rotate(g);
        front->block = (uint16_t)block;
    }
    front->colors[x & 7u] = (uint8_t)color;
    front->pending |= (uint8_t)(0x80u >> (x & 7u));
    if (front->pending == 0xff) gsu_pixel_rotate(g);
}

/* The first or last tile may already have pixels pending out of order.
 * Completing that mask partway through this run must still rotate the queue
 * before filling the rest of the tile. Only these edges need a pixel loop. */
static void gsu_span_edge(SrGsu *g, unsigned pos, unsigned n, unsigned pair) {
    const unsigned block = pos / 8u;
    SrGsuPixel *front = &g->pixels[0];
    if (front->block != block) {
        gsu_pixel_rotate(g);
        front->block = (uint16_t)block;
    }
    const unsigned first = pos & 7u;
    const unsigned end = first + n;
    const unsigned mask = (0xffu >> first) ^ (0xffu >> end);
    if ((front->pending | mask) == 0xff) {
        /* An existing last pixel can make the queue roll over early. */
        for (unsigned i = first; i < end; ++i) {
            front->colors[i] = (uint8_t)(pair >> ((i & 1u) * 8u));
            front->pending |= (uint8_t)(0x80u >> i);
            if (front->pending == 0xff) gsu_pixel_rotate(g);
        }
        return;
    }
    for (unsigned i = first; i < end; ++i)
        front->colors[i] = (uint8_t)(pair >> ((i & 1u) * 8u));
    front->pending |= (uint8_t)mask;
}

/* Spread a four-bit color into bit zero of four bytes. The two horizontal
 * parities contribute alternating bits in each resulting plane. */
static inline uint32_t gsu_span_planes(unsigned even, unsigned odd) {
    const uint32_t spread = 0x00204081u, lanes = 0x01010101u;
    return (((even & 15u) * spread) & lanes) * 0xaau |
           (((odd  & 15u) * spread) & lanes) * 0x55u;
}

/* Only visit tiles whose final bytes must be visible on return. A leading
 * partial tile can be merged here after both older slots retire. Step by
 * a column in background layout and restart at each object page or wrap. */
static void gsu_span_store(SrGsu *g, unsigned x, unsigned y, unsigned blocks,
                           unsigned pair) {
    const unsigned depth = gsu_pixel_depth(g);
    const uint32_t lo = gsu_span_planes(pair, pair >> 8);
    const uint32_t hi = depth == 8 ? gsu_span_planes(pair >> 4, pair >> 12) : 0;
    const unsigned height = ((g->scmr & 0x20u) >> 4) | ((g->scmr & 4u) >> 2);
    const bool object = (g->por & kGsuObject) || height == 3u;
    const unsigned step = (object ? 1u : 16u + 4u * height) * (8u * depth);
    unsigned column = x / 8u;
    unsigned start = gsu_pixel_start(g, y * 32u + column, depth);
    if (x & 7u) {
        unsigned mask = 0xffu >> (x & 7u);
        uint8_t *dst = g->ram + (start & (g->ram_size - 1u));
        gsu_write_planes(dst, depth, lo, mask);
        if (depth == 8) gsu_write_planes(dst + 32, 4, hi, mask);
        if (!--blocks) return;
        column = (column + 1u) & 31u;
        start = gsu_pixel_start(g, y * 32u + column, depth);
    }
    for (;;) {
        uint8_t *dst = g->ram + (start & (g->ram_size - 1u));
        gsu_write_planes(dst, depth, lo, 0xffu);
        if (depth == 8) gsu_write_planes(dst + 32, 4, hi, 0xffu);
        if (!--blocks) break;
        column = (column + 1u) & 31u;
        if (!column || (object && column == 16u))
            start = gsu_pixel_start(g, y * 32u + column, depth);
        else
            start += step;
    }
}

void sr_gsu_plot_span(SrGsu *g, unsigned count) {
    unsigned x = (uint8_t)g->r[1];
    const unsigned y = (uint8_t)g->r[2];
    g->r[1] = (uint16_t)(g->r[1] + count);
#if SNESRECOMP_GSU_CLIP_PLOT_HEIGHT
    if (gsu_clip_plot(g, y)) return;
#endif
    const bool wide = (g->scmr & 3u) == 3u;
    const unsigned mask = wide && !(g->por & kGsuFreezeHigh) ? 255u : 15u;
    if (!count || (!(g->por & kGsuPlotZero) && !(g->colr & mask))) return;
    /* Even x in the low byte and odd x in the high byte. Carry both
     * colors as a value so short edge runs need no temporary array. */
    unsigned pair = g->colr * 0x101u;
    if (!wide && (g->por & kGsuDither)) {
        unsigned low = g->colr & 15u, high = g->colr >> 4;
        pair = y & 1u ? high | (low << 8) : low | (high << 8);
    }

    SrGsuPixel *front = &g->pixels[0];
    unsigned lead = (8u - x) & 7u;
    if (!lead && front->pending && front->block == y * 32u + x / 8u) lead = 8;
    if (count >= lead + 8u) {
        /* A complete fresh block after the leading edge displaces both
         * incoming slots and the entire edge. A following pixel retires
         * the last full tile too. Recreate both queues, even stale bytes. */
        sr_gsu_flush_pixels(g);
        unsigned retired = (lead != 0) + (count - lead - 1u) / 8u;
        if (retired) gsu_span_store(g, x, y, retired, pair);
        unsigned end = x + count;
        count = end & 7u;
        x = end & 0xf8u;
        front->block = (uint16_t)(y * 32u + ((x - 1u) & 255u) / 8u);
        for (unsigned i = 0; i < 8; i += 2) {
            front->colors[i] = (uint8_t)pair;
            front->colors[i+1] = (uint8_t)(pair >> 8);
        }
        gsu_pixel_move(g);
        if (count) {
            /* The next tile starts on the same dither parity. The
             * colors are already correct, only the mask changes. */
            front->block = (uint16_t)(y * 32u + x / 8u);
            front->pending = (uint8_t)(0xffu ^ (0xffu >> count));
        } else {
            g->pixels[1].pending = 0xff;
        }
        return;
    }
    if (lead) {
        unsigned n = lead < count ? lead : count;
        gsu_span_edge(g, (y << 8) | x, n, pair);
        count -= n;
        x = (x + n) & 255u;
    }
    if (count) gsu_span_edge(g, (y << 8) | x, count, pair);
}

/* A later pixel on a different Y always changes the block. Two more
 * nonempty rows therefore retire every slot belonging to this prefix,
 * even if the incoming front and the first written block coincide.
 * Keep the pending tail on the ordinary path. Its stale color bytes
 * still depend on which lanes the prefix most recently wrote. */
static void gsu_retired_rows(SrGsu *g, unsigned first_y, const uint8_t *x,
                             const uint8_t *length, unsigned count, unsigned pitch) {
    const bool dither = (g->por & kGsuDither) != 0;
    const unsigned a = dither ? g->colr & 15u : g->colr;
    const unsigned b = dither ? g->colr >> 4 : g->colr;
    const uint32_t even = gsu_span_planes(a, b);
    const uint32_t odd = gsu_span_planes(b, a);
    const unsigned base = g->scbr * 1024u;
    const unsigned mask = g->ram_size - 1u;
    unsigned touched = 0, odd_y = 0;
    sr_gsu_flush_pixels(g);
    for (unsigned i = 0; i < count; ++i) {
        if (!length[i]) continue;
        const unsigned y = first_y + i, end = x[i] + length[i] - 1u;
        const unsigned row = base + (y / 8u) * 32u + (y & 7u) * 2u;
        const uint32_t bits = y & 1u ? odd : even;
        unsigned col = x[i] / 8u, valid = 0xffu >> (x[i] & 7u);
        unsigned lanes = 0;
        for (;;) {
            /* Each column wraps at the 8-bit PLOT X limit. A tile is
             * always aligned to 32 bytes within the physical RAM mirror. */
            uint8_t *dst = g->ram + ((row + (col & 31u) * pitch) & mask);
            if (col == end / 8u) {
                valid &= 0xffu << (7u - (end & 7u));
                gsu_write_planes(dst, 4, bits, valid);
                lanes |= valid;
                break;
            }
            gsu_write_planes(dst, 4, bits, valid);
            lanes |= valid;
            valid = 0xffu;
            ++col;
        }
        touched |= lanes;
        odd_y = y & 1u ? odd_y | lanes : odd_y & ~lanes;
    }
    /* Rotation copies colors from front to back without clearing the
     * front bytes. Restore just the last writer of each touched lane.
     * Both pending masks are empty. The two tail rows reconstruct both
     * block identities, the back bytes and the pending masks. */
    for (unsigned j = 0; j < 8; ++j) {
        unsigned bit = 0x80u >> j;
        if (touched & bit)
            g->pixels[0].colors[j] = (uint8_t)(((j & 1u) ^ !!(odd_y & bit)) ? b : a);
    }
}

void sr_gsu_plot_rows(SrGsu *g, unsigned first_y, const uint8_t *x,
                      const uint8_t *length, unsigned rows) {
    const unsigned height = ((g->scmr & 0x20u) >> 4) | ((g->scmr & 4u) >> 2);
    const unsigned limit = 128u + 32u * height;
    unsigned start = 0;
    if (rows >= 4 && gsu_pixel_depth(g) == 4 && !(g->por & kGsuObject) &&
        height != 3 && first_y < limit && rows <= limit - first_y &&
        ((g->por & kGsuPlotZero) || (g->colr & 15u))) {
        unsigned end = rows, tail = 0;
        while (end && tail < 2) tail += length[--end] != 0;
        while (start < end && !length[start]) ++start;
        if (start < end) {
            gsu_retired_rows(g, first_y, x, length, end, limit * 4u);
            start = end;
        }
    }
    for (unsigned i = start; i < rows; ++i) {
        g->r[1] = x[i];
        g->r[2] = (uint16_t)(first_y + i);
        if (length[i]) sr_gsu_plot_span(g, length[i]);
    }
}

uint8_t sr_gsu_rpix(SrGsu *g) {
    sr_gsu_flush_pixels(g);
    const unsigned x = (uint8_t)g->r[1], y = (uint8_t)g->r[2];
    const unsigned depth = gsu_pixel_depth(g);
    const unsigned start = gsu_pixel_start(g, y * 32u + x / 8u, depth);
    const unsigned bit = 0x80u >> (x & 7u);
    unsigned color = 0;
    for (unsigned p = 0; p < depth; ++p) {
        const unsigned offset = start + (p / 2u) * 16u + (p & 1u);
        if (g->ram[offset & (g->ram_size - 1u)] & bit) color |= 1u << p;
    }
    return (uint8_t)color;
}
