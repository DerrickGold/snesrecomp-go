/* Exercise the same private implementation as the cartridge without
 * requiring a ROM, generated program or the rest of the SNES runtime. */
#include "../src/snes/gsu_pixel.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define CHECK(expr) do { \
    if (!(expr)) { \
        fprintf(stderr, "GSU pixel check failed on line %d: %s\n", __LINE__, #expr); \
        exit(1); \
    } \
} while (0)

static uint8_t ram[128 * 1024], expected[sizeof(ram)];

static void check_modes(void) {
    memset(ram, 0xff, sizeof(ram));
    SrGsu g = {.ram = ram, .ram_size = sizeof(ram)};
    static const uint8_t colors[] = {0xab, 0x5a, 0x5b, 0x5a};
    for (unsigned i = 0; i < 4; ++i) {
        g.colr = 0x56;
        g.por = (uint8_t)(i * 4);
        sr_gsu_color(&g, 0xab);
        CHECK(g.colr == colors[i]);
    }

    g.scmr = 1;
    g.por = 2;
    g.colr = 0x50;
    g.r[1] = 1;
    sr_gsu_plot(&g);
    CHECK(sr_gsu_rpix(&g) == 15); /* transparency precedes dither */
    g.colr = 0x53;
    sr_gsu_plot(&g);
    CHECK(sr_gsu_rpix(&g) == 5);
    g.r[2] = 1;
    sr_gsu_plot(&g);
    CHECK(sr_gsu_rpix(&g) == 3);

    g.scmr = 0;
    g.por = 0;
    g.colr = 4;
    sr_gsu_plot(&g);
    CHECK(sr_gsu_rpix(&g) == 0); /* 2bpp also tests the entire low nibble */
    g.scmr = 3;
    g.por = 2;
    g.colr = 0x80;
    sr_gsu_plot(&g);
    CHECK(sr_gsu_rpix(&g) == 0x80); /* 8bpp ignores dither */
    g.por = 8;
    g.colr = 0x40;
    sr_gsu_plot(&g);
    CHECK(sr_gsu_rpix(&g) == 0x80); /* frozen high nibble is transparent */
    g.por = 9;
    sr_gsu_plot(&g);
    CHECK(sr_gsu_rpix(&g) == 0x40);
}

static void check_writeback(void) {
    memset(ram, 0, sizeof(ram));
    SrGsu g = {.ram = ram, .ram_size = 32768, .scbr = 32, .colr = 1};
    for (unsigned i = 0; i < 8; ++i) {
        g.r[1] = (uint16_t)i;
        sr_gsu_plot(&g);
    }
    CHECK(!ram[0]); /* full row is queued */
    g.r[1] = 0;
    g.colr = 2;
    sr_gsu_plot(&g);
    CHECK(!ram[0]);
    CHECK(sr_gsu_rpix(&g) == 2);
    CHECK(ram[0] == 0x7f && ram[1] == 0x80); /* older row writes first */
    g.r[1] = 7;
    sr_gsu_plot(&g);
    g.r[2] = 1;
    sr_gsu_plot(&g);
    CHECK(ram[0] == 0x7f);
    ram[0] = 0xff; /* other pixels may change before a partial write */
    g.r[2] = 2;
    sr_gsu_plot(&g);
    CHECK(ram[0] == 0xfe && ram[1] == 0x81 && !ram[3]);
    sr_gsu_flush_pixels(&g);
    CHECK(ram[3] == 1 && ram[5] == 1);
    ram[5] = 0;
    CHECK(sr_gsu_rpix(&g) == 0); /* reading again must sample RAM */
}

/* Traverse tiles in physical memory order, deriving coordinates from the
 * tile number. Build each bitplane one bit at a time as an independent
 * check of the packed writes, including complete and partial rows. */
static void check_layout(unsigned mode, unsigned height) {
    static const uint8_t bpp[] = {2, 4, 4, 8};
    static const uint8_t scmr_height[] = {0, 4, 32, 36, 0};
    static const unsigned rows[] = {16, 20, 24, 32, 32};
    const unsigned planes = bpp[mode];
    SrGsu g = {.ram = ram, .ram_size = sizeof(ram), .scbr = 127, .rambr = 1,
               .scmr = (uint8_t)(mode | scmr_height[height]),
               .por = (uint8_t)(height == 4 ? 17 : 1)};
    memset(ram, 0xa5, sizeof(ram));
    memset(expected, 0xa5, sizeof(expected));
    unsigned seed = 123456789;
    for (unsigned tile = 0; tile < 32 * rows[height]; ++tile) {
        unsigned column = tile / rows[height], row = tile % rows[height];
        if (height >= 3) {
            column = (tile & 15) + ((tile >> 4) & 16);
            row = ((tile >> 4) & 15) + ((tile >> 5) & 16);
        }
        for (unsigned y = 0; y < 8; ++y) {
            g.r[2] = (uint16_t)(0xcd00 + row * 8 + y);
            for (unsigned x = 0; x < 8; ++x) {
                seed = 1664525u * seed + 1013904223u;
                if ((y & 1) && (seed & 4)) continue;
                g.r[1] = (uint16_t)(0xab00 + column * 8 + x);
                g.colr = (uint8_t)(seed >> 24);
                sr_gsu_plot(&g);
                for (unsigned p = 0; p < planes; ++p) {
                    unsigned byte = 127 * 1024 + tile * planes * 8 + 2 * y;
                    byte += (p & ~1u) * 8 + p % 2;
                    uint8_t *dst = &expected[byte % sizeof(expected)];
                    if ((g.colr >> p) & 1) *dst |= (uint8_t)(128u >> x);
                    else *dst &= (uint8_t)~(128u >> x);
                }
            }
        }
    }
    sr_gsu_flush_pixels(&g);
    CHECK(memcmp(ram, expected, sizeof(ram)) == 0);
    CHECK(sr_gsu_rpix(&g) == (g.colr & ((1u << planes) - 1u)));
}

static uint32_t next_random(void) {
    static uint32_t seed = 4711;
    seed = 1664525u * seed + 1013904223u;
    return seed;
}

/* The scalar and span paths share their pixel commit code. Check the
 * final RAM against an independent one-bit-at-a-time writer as well.
 * Its object tile number follows the x and y bits in memory order. */
static void reference_pixel(const SrGsu *g, unsigned x, unsigned y, unsigned color) {
    static const unsigned bpp[] = {2, 4, 4, 8};
    const unsigned depth = bpp[g->scmr & 3];
    unsigned tile;
    if ((g->por & 16) || (g->scmr & 36) == 36) {
        tile = ((x & 0x78) >> 3) | ((y & 0x78) << 1) |
               ((x & 0x80) << 1) | ((y & 0x80) << 2);
    } else {
        unsigned rows = 16 + (g->scmr & 4) + ((g->scmr & 32) >> 2);
        tile = (x / 8) * rows + y / 8;
    }
    unsigned base = g->scbr * 1024u + tile * depth * 8 + (y % 8) * 2;
    unsigned bit = 128u >> (x % 8);
    for (unsigned p = 0; p < depth; ++p) {
        unsigned byte = base + (p & ~1u) * 8 + p % 2;
        uint8_t *dst = &expected[byte % g->ram_size];
        if (color & (1u << p)) *dst |= bit;
        else *dst &= ~bit;
    }
}

/* The board API accepts byte-aligned RAM. Exercise both word-aligned
 * and odd bases, all possible pending masks, and displacement of a row
 * whose stale colors must also survive. Follow it with a full span. */
static void check_plane_pairs(void) {
    enum { size = 32768 };
    static _Alignas(4) uint8_t buffer[size + 8];
    for (unsigned alignment = 0; alignment < 4; ++alignment)
    for (unsigned mode = 0; mode < 4; ++mode) {
        SrGsu g = {.ram = buffer + 4 + alignment, .ram_size = size,
                   .scmr = (uint8_t)mode, .por = 1};
        memset(buffer, 0x5a, sizeof buffer);
        memset(expected, 0x5a, size);
        for (unsigned mask = 0; mask < 256; ++mask) {
            SrGsuPixel row = {.block = 0, .pending = (uint8_t)mask};
            for (unsigned x = 0; x < 8; ++x) {
                row.colors[x] = (uint8_t)(next_random() >> 24);
                if (mask & (128u >> x)) reference_pixel(&g, x, 0, row.colors[x]);
            }
            g.pixels[0] = row;
            g.r[1] = 8;
            g.colr = (uint8_t)(next_random() >> 24);
            sr_gsu_plot(&g);
            CHECK(g.pixels[1].block == row.block && g.pixels[1].pending == mask);
            CHECK(memcmp(g.pixels[1].colors, row.colors, sizeof row.colors) == 0);
            reference_pixel(&g, 8, 0, g.colr);

            g.r[1] = 9;
            g.colr = (uint8_t)(next_random() >> 24);
            sr_gsu_plot_span(&g, 26);
            for (unsigned x = 9; x < 35; ++x) reference_pixel(&g, x, 0, g.colr);
            sr_gsu_flush_pixels(&g);
            CHECK(memcmp(g.ram, expected, size) == 0);
            CHECK(g.ram[-1] == 0x5a && g.ram[size] == 0x5a);
        }
    }
}

/* Only new plots may be discarded. Slots from an earlier mode still
 * commit, and RPIX still reads the addressed row even when it aliases
 * a pixel in the next column. Use literal SCMR encodings as the oracle. */
static bool accepts_plot(const SrGsu *g, uint8_t y) {
    if (!SNESRECOMP_GSU_CLIP_PLOT_HEIGHT || (g->por & 16)) return true;
    switch (g->scmr & 36) {
    case 0: return y < 128;
    case 4: return y < 160;
    case 32: return y < 192;
    default: return true;
    }
}

static void check_plot_height(void) {
    const uint8_t modes[] = {0, 4, 32, 36};
    const unsigned heights[] = {128, 160, 192, 256};
    for (unsigned mode = 0; mode < 4; ++mode)
    for (unsigned depth = 0; depth < 4; ++depth) {
        SrGsu g = {.ram = ram, .ram_size = sizeof ram, .scmr = (uint8_t)(modes[mode] | depth),
                   .sfr = 0x1234, .por = 1};
        if (mode != 3) {
            /* The first row past a column can address the top of the
             * next. Seed that location through the in-range coordinate. */
            memset(ram, 0, sizeof ram);
            g.r[1] = 11;
            g.r[2] = 0;
            g.colr = 1;
            sr_gsu_plot(&g);
            g.r[1] = 3;
            g.r[2] = (uint16_t)heights[mode];
            CHECK(sr_gsu_rpix(&g) == 1);
            g.colr = 2;
            sr_gsu_plot(&g);
            CHECK(g.r[1] == 3); /* the caller advances scalar PLOT */
            CHECK(sr_gsu_rpix(&g) == (SNESRECOMP_GSU_CLIP_PLOT_HEIGHT ? 1 : 2));
            g.r[1] = 11;
            g.r[2] = 0;
            CHECK(sr_gsu_rpix(&g) == (SNESRECOMP_GSU_CLIP_PLOT_HEIGHT ? 1 : 2));
        }

        const unsigned rows[] = {heights[mode] - 1, heights[mode], 192, 255, 256};
        for (unsigned obj = 0; obj <= 1; ++obj)
        for (unsigned row = 0; row < sizeof rows / sizeof rows[0]; ++row)
        for (unsigned span = 0; span <= 1; ++span) {
            memset(ram, 0, sizeof ram);
            memset(expected, 0, sizeof expected);
            g.por = (uint8_t)(1 | obj * 16);
            /* Leave two distinct pending rows. A suppressed write must
             * neither rotate nor commit either, even for a long span. */
            g.colr = 1;
            for (unsigned i = 1; i <= 2; ++i) {
                g.r[1] = 32;
                g.r[2] = (uint16_t)i;
                sr_gsu_plot(&g);
                reference_pixel(&g, 32, i, 1);
            }
            SrGsuPixel slots[2];
            memcpy(slots, g.pixels, sizeof slots);
            g.colr = 3;
            g.r[1] = 0xfffc;
            g.r[2] = (uint16_t)(0xaa00u + rows[row]);
            const uint8_t y = (uint8_t)g.r[2];
            const unsigned count = span ? 21 : 1;
            if (span) sr_gsu_plot_span(&g, count);
            else sr_gsu_plot(&g);
            CHECK(g.r[1] == (span ? 17 : 0xfffc) && g.r[2] == 0xaa00u + rows[row]);
            CHECK(g.sfr == 0x1234);
            if (accepts_plot(&g, y)) {
                for (unsigned i = 0; i < count; ++i)
                    reference_pixel(&g, (252 + i) & 255, y, 3);
            } else {
                CHECK(memcmp(slots, g.pixels, sizeof slots) == 0);
                for (unsigned i = 0; i < sizeof ram; ++i) CHECK(!ram[i]);
            }
            g.r[1] = 252;
            CHECK(sr_gsu_rpix(&g) == (accepts_plot(&g, y) ? 3 : 0));
            CHECK(memcmp(ram, expected, sizeof ram) == 0);
        }
    }
}

static void check_pending_spans(void) {
    for (unsigned i = 0; i < sizeof ram; ++i)
        ram[i] = expected[i] = (uint8_t)(next_random() >> 24);
    /* Start near the object page boundary or X wrap. Overlap the slots
     * or put the older one in the other Y page. In 8bpp object mode
     * those two pages alias on a 32 KiB board. */
    for (unsigned i = 0; i < 1024; ++i) {
        SrGsu g = {
            .ram = ram, .ram_size = 32768u << (i % 3), .scbr = 255,
            .scmr = (uint8_t)((i & 7u) | ((i & 8u) << 2)),
            .por = (uint8_t)(3 | (i & 16u)), .colr = 0xa5
        };
        unsigned x = (i & 32 ? 248u : 120u) + (next_random() >> 29);
        unsigned y = next_random() >> 24;
        g.r[1] = (uint16_t)(0xff00u + x);
        g.r[2] = (uint16_t)y;
        for (int slot = 1; slot >= 0; --slot) {
            SrGsuPixel *row = &g.pixels[slot];
            unsigned sy = slot && (i & 64) ? y ^ 128u : y;
            row->block = (uint16_t)(sy * 32 + x / 8);
            row->pending = (uint8_t)(next_random() >> 24);
            for (unsigned k = 0; k < 8; ++k) {
                row->colors[k] = (uint8_t)(next_random() >> 24);
                if (row->pending & (128u >> k))
                    reference_pixel(&g, (x & ~7u) + k, sy, row->colors[k]);
            }
        }
        unsigned count = (i & 128) ? 0 : 33 + (next_random() >> 26);
        for (unsigned j = 0; j < count; ++j) {
            unsigned px = (x + j) % 256;
            unsigned color = (g.scmr & 3) == 3 ? 0xa5 : ((px + y) % 2 ? 10 : 5);
            if (accepts_plot(&g, (uint8_t)y)) reference_pixel(&g, px, y, color);
        }
        sr_gsu_plot_span(&g, count);
        sr_gsu_flush_pixels(&g);
        CHECK(memcmp(ram, expected, sizeof ram) == 0);
    }
}

static void check_pixel_state(const SrGsu *actual, const SrGsu *scalar) {
    CHECK(memcmp(actual->r, scalar->r, sizeof scalar->r) == 0);
    CHECK(actual->sfr == scalar->sfr && actual->ramaddr == scalar->ramaddr);
    CHECK(actual->scmr == scalar->scmr && actual->scbr == scalar->scbr);
    CHECK(actual->por == scalar->por && actual->colr == scalar->colr);
    CHECK(actual->rambr == scalar->rambr && actual->ram_size == scalar->ram_size);
    CHECK(actual->pc == scalar->pc && actual->instructions == scalar->instructions);
    for (unsigned i = 0; i < 2; ++i) {
        const SrGsuPixel *a = &actual->pixels[i], *b = &scalar->pixels[i];
        CHECK(a->block == b->block && a->pending == b->pending);
        CHECK(memcmp(a->colors, b->colors, sizeof a->colors) == 0);
    }
}

/* A batch must be indistinguishable from both individual spans and
 * individual PLOTs. Include the stale bytes in both slots, even when the
 * pending mask is empty. A flush alone would hide early writeback. */
static void compare_rows(SrGsu *batch, unsigned first_y, const uint8_t *x,
                         const uint8_t *length, unsigned rows) {
    SrGsu scalar = *batch, spans = *batch;
    scalar.ram = ram;
    spans.ram = expected;
    memcpy(spans.ram, ram, batch->ram_size);
    memcpy(batch->ram, ram, batch->ram_size);
    for (unsigned i = 0; i < rows; ++i) {
        scalar.r[1] = spans.r[1] = x[i];
        scalar.r[2] = spans.r[2] = (uint16_t)(first_y + i);
        if (length[i]) sr_gsu_plot_span(&spans, length[i]);
        for (unsigned j = 0; j < length[i]; ++j) {
            sr_gsu_plot(&scalar);
            ++scalar.r[1];
        }
    }
    sr_gsu_plot_rows(batch, first_y, rows ? x : NULL, rows ? length : NULL, rows);
    check_pixel_state(batch, &scalar);
    check_pixel_state(&spans, &scalar);
    CHECK(memcmp(batch->ram, ram, scalar.ram_size) == 0);
    CHECK(memcmp(expected, ram, scalar.ram_size) == 0);
    sr_gsu_flush_pixels(&scalar);
    sr_gsu_flush_pixels(&spans);
    sr_gsu_flush_pixels(batch);
    CHECK(memcmp(batch->ram, ram, scalar.ram_size) == 0);
    CHECK(memcmp(expected, ram, scalar.ram_size) == 0);
}

/* Exercise the 4bpp batch itself with a sparse dithered prefix. Two
 * one-pixel tail rows leave most lanes untouched, so stale colors from
 * the prefix and from the incoming front slot remain observable. */
static void check_sparse_rows(void) {
    static _Alignas(4) uint8_t buffer[32768 + 1];
    static const uint8_t heights[] = {0, 4, 32};
    static const uint8_t length[] = {0, 1, 2, 0, 1, 1, 0};
    /* Cross a tile, wrap X, or rewrite lane 2 with opposite Y parity. */
    static const uint8_t starts[] = {7, 255, 1};
    for (unsigned mode = 1; mode <= 2; ++mode)
    for (unsigned h = 0; h < 3; ++h)
    for (unsigned edge = 0; edge < 3; ++edge)
    for (unsigned alignment = 0; alignment <= 1; ++alignment)
    for (unsigned tail = 0; tail <= 1; ++tail) {
        const uint8_t x[] = {0, 2, starts[edge], 0, 3, 6, 0};
        const unsigned first_y = alignment ? 8 : 7;
        SrGsu g = {
            .ram = buffer + alignment, .ram_size = 32768, .scbr = 31,
            .scmr = (uint8_t)(0x18u | heights[h] | mode), .por = 2, .colr = 0xa3
        };
        /* Either complete the front mask at the first plot or start with
         * the front block matching the first tail row. Both slots alias. */
        g.pixels[0].block = g.pixels[1].block = (uint16_t)((first_y + (tail ? 4 : 1)) * 32u);
        g.pixels[0].pending = 0xdf;
        g.pixels[1].pending = 0x3c;
        for (unsigned i = 0; i < 8; ++i) {
            g.pixels[0].colors[i] = (uint8_t)(0x80u + i);
            g.pixels[1].colors[i] = (uint8_t)(0x4fu - i);
        }
        memset(ram, 0x5a, g.ram_size);
        compare_rows(&g, first_y, x, length, sizeof length);
    }
}

static void check_rows(void) {
    static _Alignas(4) uint8_t buffer[sizeof ram + 8];
    static const uint8_t widths[] = {1, 7, 8, 9, 0, 15, 16, 17, 127, 128, 254, 255};
    static const struct { unsigned first_y; uint8_t por, colr; } cases[] = {
        {0, 0, 0x75}, {5, 1, 0x39}, {125, 2, 0xa3}, {0xfffc, 3, 0x4b},
        {3, 1, 0x00}, {155, 3, 0x56}, {189, 0, 0x84}, {250, 0, 0x00},
        {0xfff0, 17, 0xf1}, {120, 19, 0xd7}, {255, 16, 0x93}, {0, 18, 0x47},
        {0, 2, 0xa0}, {0xfffe, 8, 0x90}, {7, 9, 0xf0}, {0xffff, 1, 0xab}
    };
    for (unsigned i = 0; i < sizeof ram; ++i) ram[i] = (uint8_t)(next_random() >> 24);
    for (unsigned c = 0; c < sizeof cases / sizeof cases[0]; ++c)
    for (unsigned m = 0; m < 64; ++m) {
        /* Cross every depth (including both 4bpp modes), height and host
         * alignment with each pattern. Cycle through every count 0..256. */
        unsigned trial = c * 64 + m, rows = (trial * 73u) % 257u;
        unsigned first_y = cases[c].first_y;
        SrGsu g = {
            .ram = buffer + 4 + (m >> 4), .ram_size = 32768u << (trial % 3),
            .scmr = (uint8_t)(0x18u | (m & 7u) | ((m & 8u) << 2)),
            .scbr = (uint8_t)(next_random() >> 24), .rambr = 1, .ramaddr = 0xaced,
            .por = cases[c].por, .colr = cases[c].colr, .sfr = 0x5a93,
            .pc = 0x8765, .instructions = 1234
        };
        for (unsigned j = 0; j < 16; ++j) g.r[j] = (uint16_t)(0x8420u + j);
        uint8_t x[256], length[256];
        for (unsigned i = 0; i < rows; ++i) {
            switch (c % 4) {
            case 0: x[i] = 16; length[i] = 128; break;
            case 1: x[i] = (uint8_t)(i & 15); length[i] = 107; break;
            case 2:
                x[i] = (uint8_t)((i & 1 ? 248 : 120) + (m & 7));
                length[i] = i + 1 == rows ? 0 : widths[i % sizeof widths];
                break;
            default:
                x[i] = (uint8_t)(next_random() >> 24);
                length[i] = c == 15 ? 0 : (uint8_t)(next_random() >> 24);
                break;
            }
        }
        /* Start fresh or merge with a partial first tile. The older slot
         * may alias that tile, even across pages on a small board. */
        if (c >= 4) {
            for (unsigned j = 0; j < 2; ++j) {
                SrGsuPixel *slot = &g.pixels[j];
                unsigned y = (uint8_t)first_y ^ (j && (m & 4) ? 128u : 0);
                slot->block = (uint16_t)(y * 32u + (rows ? x[0] / 8u : 0));
                slot->pending = (uint8_t)(j ? next_random() >> 24 : trial);
                for (unsigned k = 0; k < 8; ++k)
                    slot->colors[k] = (uint8_t)(next_random() >> 24);
            }
        }
        g.ram[-1] = g.ram[g.ram_size] = 0x5a;
        compare_rows(&g, first_y, x, length, rows);
        CHECK(g.ram[-1] == 0x5a && g.ram[g.ram_size] == 0x5a);
    }
}

/* Differential oracle for LOOP/PLOT. Check the unflushed queue as well as
 * the visible bytes. Matching only after a flush misses early writes. */
static void compare_span(SrGsu *actual, unsigned count) {
    SrGsu scalar = *actual;
    scalar.ram = expected;
    for (unsigned i = 0; i < count; ++i) {
        sr_gsu_plot(&scalar);
        ++scalar.r[1];
    }
    sr_gsu_plot_span(actual, count);
    check_pixel_state(actual, &scalar);
    CHECK(memcmp(ram, expected, sizeof ram) == 0);
    sr_gsu_flush_pixels(&scalar);
    sr_gsu_flush_pixels(actual);
    CHECK(memcmp(ram, expected, sizeof ram) == 0);
}

static void check_spans(void) {
    for (unsigned i = 0; i < sizeof ram; ++i)
        ram[i] = expected[i] = (uint8_t)(next_random() >> 24);
    /* Exercise every mask of pre-existing pixels in the starting tile.
     * A discontinuous mask can roll over before the last pixel. */
    for (unsigned mask = 0; mask < 256; ++mask) {
        SrGsu g = {.ram = ram, .ram_size = 32768, .scmr = 0x39, .colr = 11};
        for (unsigned start = 0; start < 8; ++start) {
            g.r[1] = (uint16_t)(0xfff8u + start);
            g.pixels[0].block = 31;
            g.pixels[0].pending = (uint8_t)mask;
            g.pixels[1].block = 31;
            g.pixels[1].pending = 0xff;
            compare_span(&g, 8 - start);
        }
    }
    for (unsigned i = 0; i < 4096; ++i) {
        SrGsu g = {
            .ram = ram, .ram_size = 32768u << (i % 3),
            .scbr = (uint8_t)(next_random() >> 24),
            .scmr = (uint8_t)((i & 7u) | ((i & 8u) << 2)),
            .por = (uint8_t)((i >> 4) & 31u),
            .colr = i & 512 ? (uint8_t)(next_random() & 0xf0u)
                            : (uint8_t)(next_random() >> 24),
            .sfr = (uint16_t)next_random()
        };
        g.r[1] = (uint16_t)(next_random() >> 16);
        g.r[2] = (uint16_t)(next_random() >> 16);
        for (unsigned j = 0; j < 2; ++j) {
            SrGsuPixel *slot = &g.pixels[j];
            slot->block = (uint16_t)(next_random() >> 19);
            slot->pending = (uint8_t)(next_random() >> 24);
            for (unsigned k = 0; k < 8; ++k)
                slot->colors[k] = (uint8_t)(next_random() >> 24);
        }
        if (i & 1024)
            g.pixels[0].block = (uint16_t)((uint8_t)g.r[2] * 32u + (uint8_t)g.r[1] / 8u);
        unsigned count = (next_random() >> 16) % (i < 2048 ? 24u : 600u);
        if (i >= 4080) count = 65536u;
        compare_span(&g, count);
    }
}

int main(void) {
    check_plot_height();
    check_plane_pairs();
    check_spans();
    check_pending_spans();
    check_rows();
    check_sparse_rows();
    check_modes();
    check_writeback();
    for (unsigned mode = 0; mode < 4; ++mode)
        for (unsigned height = 0; height < 5; ++height)
            check_layout(mode, height);
    return 0;
}
