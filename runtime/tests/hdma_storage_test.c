/* Compare the actual scanline transfer with individual ppu_write calls.
 * The same fixture is compiled with paging on and off. No ROM is needed. */
/* Exercise the optional observer in this private copy of the line walker. */
#ifndef SNESRECOMP_HDMA_CLOCKS
#define SNESRECOMP_HDMA_CLOCKS 1
#endif
#ifndef SNESRECOMP_HDMA_STABLE_SPANS
#define SNESRECOMP_HDMA_STABLE_SPANS 1
#endif
#include "runner_hdma_internal.h"
#include "snes/dsp1.h"
#include "snesrecomp/runner/mode7_packet.h"
#include <stdio.h>
#include <stdlib.h>

SrEventMask g_sr_runner_event_mask;
static uint8_t image[0x20000], ram[0x20000];
static unsigned event_count, memory_count;
static uint32_t event_address[4], event_value[4];
static bool enable_observer_on_palette_write;

void sr_runner_emit_event(Snes *s, SrEventMask mask, SrRunnerEvent *event) {
    (void)s; (void)mask; (void)event;
}
void sr_runner_emit_memory_write(Snes *s, SrMemoryRegion region, uint32_t address,
                                 uint32_t old, uint32_t value, uint32_t width) {
    (void)s; (void)region; (void)address; (void)old; (void)value; (void)width;
}
void sr_runner_emit_ppu_memory_write(Ppu *p, SrMemoryRegion region, uint32_t address,
                                     uint32_t old, uint32_t value, uint32_t width) {
    (void)p; (void)region; (void)address; (void)old; (void)value; (void)width;
    ++memory_count;
    if (enable_observer_on_palette_write)
        g_sr_runner_event_mask |= SR_EVENT_MASK_REGISTER_ACCESS;
}
void sr_runner_emit_register_access(Snes *s, bool write, uint32_t address,
                                    uint32_t value, uint32_t width) {
    (void)s; (void)write; (void)width;
    if (event_count >= 4u) abort();
    event_address[event_count] = address;
    event_value[event_count++] = value;
}
#if SNESRECOMP_ROM_PAGING
/* A one-page test pager whose bytes are overwritten on every page change. */
static uint8_t cache[4];
static uint32_t page = UINT32_MAX;
uint8_t sr_platform_rom_read8(uint32_t offset) {
    if (offset >= sizeof image) abort();
    if (page != offset / sizeof cache) {
        page = offset / sizeof cache;
        memcpy(cache, image + page * sizeof cache, sizeof cache);
    }
    return cache[offset % sizeof cache];
}
#if SNESRECOMP_ROM_WORD_ACCESS
static unsigned word_reads;
uint16_t sr_platform_rom_read16(uint32_t offset) {
    ++word_reads;
    const uint16_t lo = sr_platform_rom_read8(offset);
    return lo | ((uint16_t)sr_platform_rom_read8(offset + 1u) << 8);
}
#endif
void sr_platform_rom_copy(uint32_t offset, void *dest, size_t size) {
    for (size_t i = 0; i < size; ++i) ((uint8_t *)dest)[i] = sr_platform_rom_read8(offset + i);
}
#endif

#if SR_HDMA_HAS_MATRIX_PLAN
#if SNESRECOMP_HDMA_MATRIX_SPANS
static int16_t captured[127][4];
static bool decline;
static unsigned captured_rows;

static bool capture_span(const Ppu *ppu, int line, unsigned count,
                         const uint8_t *const stream[4]) {
    if (decline) return false;
    if (line != 21 || count > 127) abort();
    captured_rows = count;
    for (unsigned row = 0; row < count; ++row) {
        for (unsigned m = 0; m < 4; ++m) {
            const uint8_t *p = stream[m];
            captured[row][m] = row && p
                ? (int16_t)(p[2 * row - 2] | (uint16_t)p[2 * row - 1] << 8)
                : ppu->m7matrix[m];
        }
    }
    return true;
}

static void test_window_lines(Snes *snes, Ppu *actual, Ppu *expected) {
    for (unsigned indirect = 0; indirect < 2; ++indirect) {
        for (unsigned stop = 0; stop <= 7; ++stop) {
            PpuScanoutHdma state[4] = {0}, ref[4];
            HdmaMatrixPlan plan = {0};
            ppu_reset(actual);
            ppu_reset(expected);
            for (unsigned i = 0; i < 4; ++i) {
                const unsigned addr = 0x401 + 128 * i;
                DmaChannel dma = {.hdmaActive = true, .aBank = 0x7e, .indBank = 0x7e,
                    .mode = i == 1 ? 4 : 2, .indirect = indirect,
                    .bAdr = i == 1 ? 0x26 : 0x1b};
                scanout_hdma_init(snes, &state[i], &dma);
                state[i].repeat_count = i == 3 ? 9 : 0x8a;
                state[i].table.offset = addr;
                state[i].indirect = scanout_hdma_cursor(snes, 0x7e0000 + addr);
                if (i < 3) state[i].next = &state[i+1];
                ref[i] = state[i];
                for (unsigned k = 0; k < 40; ++k) ram[addr + k] = (uint8_t)(k / 6 + i);
            }
            captured_rows = 0;
            snes->ppu = actual;
            if (scanout_matrix_span(snes, state, &plan, 21, 7) ||
                captured_rows || plan.remaining != 7) abort();
            for (unsigned row = 0; row < stop; ++row) {
                /* The sink observes every row. Repeated values must still
                 * advance generation, and later matrix writes must win. */
                uint32_t gen = g_sr_ppu_window_gen, repeated = g_sr_ppu_repeated_window_writes;
                if (!scanout_matrix_line(snes, state, &plan)) abort();
                if (g_sr_ppu_window_gen != gen + 4) abort();
                uint32_t same = g_sr_ppu_repeated_window_writes - repeated;
                snes->ppu = expected;
                for (unsigned i = 0; i < 4; ++i) scanout_hdma_line(snes, &ref[i]);
                if (g_sr_ppu_repeated_window_writes != repeated + 2 * same ||
                    actual->m7prev != expected->m7prev ||
                    memcmp(actual->m7matrix, expected->m7matrix, sizeof actual->m7matrix) ||
                    actual->window1left != expected->window1left ||
                    actual->window1right != expected->window1right ||
                    actual->window2left != expected->window2left ||
                    actual->window2right != expected->window2right) abort();
                snes->ppu = actual;
            }
            if (stop < 7) {
                g_sr_runner_event_mask = SR_EVENT_MASK_REGISTER_ACCESS;
                if (scanout_matrix_line(snes, state, &plan)) abort();
                g_sr_runner_event_mask = 0;
            }
            if (plan.remaining) abort();
            for (unsigned i = 0; i < 4; ++i)
                if (state[i].table.offset != ref[i].table.offset ||
                    state[i].indirect.offset != ref[i].indirect.offset ||
                    state[i].repeat_count != ref[i].repeat_count) abort();
            HdmaCursor *src = indirect ? &state[1].indirect : &state[1].table;
            src->offset = sizeof ram - 7;
            if (scanout_matrix_plan(state, &plan, snes)) abort();
            *src = scanout_hdma_source(HDMA_ROM, 7, image, sizeof image);
            if (scanout_matrix_plan(state, &plan, snes)) abort();
        }
    }
}

static void test_matrix_span(Snes *snes, Ppu *actual, Ppu *expected) {
    g_sr_ppu_scanout_span = capture_span;
    test_window_lines(snes, actual, expected);
    for (unsigned n = 2; n <= 127; ++n) {
        for (unsigned kind = 0; kind < 8; ++kind) {
            PpuScanoutHdma state[5] = {0}, ref[5];
            ppu_reset(actual);
            ppu_reset(expected);
            for (unsigned i = 0; i < 5; ++i) {
                /* Two interleaved streams with idle peers, then a mix of
                 * single and double writes overlapping in channel order. */
                const bool pair = (kind == 6 && i < 2) || (kind == 7 && !(i & 1u));
                const unsigned matrix = kind == 6 && i < 2 ? 2 * i :
                    kind == 7 && i == 4 ? 1 : i & 3u;
                const unsigned addr = 0x3000 + 512 * i + (kind == 6 ? 0 : 1);
                DmaChannel dma = {.hdmaActive = true, .aBank = 0x7e, .indBank = 0x7e,
                    .mode = (i & 1u ? 6 : 2) | pair, .indirect = i & 1u, .bAdr = 0x1b + matrix};
                scanout_hdma_init(snes, &state[i], &dma);
                const bool idle = kind == 0 || (kind == 1 && i != 2) || (kind == 6 && i >= 2);
                state[i].repeat_count = (uint8_t)(n | (idle ? 0 : 128));
                state[i].table.offset = addr;
                state[i].indirect = scanout_hdma_cursor(snes, 0x7e0000 + addr);
                /* Direct and indirect ROM on an evicting four-byte page
                 * cache, with odd offsets, a WRAM peer and duplicate writes. */
                uint8_t *storage = ram;
                if (kind == 5 || (kind == 4 && i != 2) || (kind == 7 && i == 1)) {
                    HdmaCursor *src = dma.indirect ? &state[i].indirect : &state[i].table;
                    *src = scanout_hdma_source(HDMA_ROM, addr, image, sizeof image);
                    storage = image;
                }
                if (i < 4) state[i].next = &state[i+1];
                ref[i] = state[i];
                for (unsigned b = 0; b < n * (pair ? 4 : 2); ++b)
                    storage[addr + b] = (uint8_t)(b * 47 + i * 29 + n);
            }
            snes->ppu = actual;
            HdmaMatrixPlan plan = {0};
            captured_rows = 0;
            decline = true;
            if (scanout_matrix_span(snes, state, &plan, 21, n) || plan.remaining) abort();
            if (actual->m7prev) abort();
            for (unsigned i = 0; i < 5; ++i)
                if (state[i].table.offset != ref[i].table.offset ||
                    state[i].indirect.offset != ref[i].indirect.offset ||
                    state[i].repeat_count != ref[i].repeat_count) abort();
            decline = false;
            g_sr_runner_event_mask = SR_EVENT_MASK_MEMORY_WRITE;
            if (scanout_matrix_span(snes, state, &plan, 21, n)) abort();
            g_sr_runner_event_mask = SR_EVENT_MASK_REGISTER_ACCESS;
            if (scanout_matrix_span(snes, state, &plan, 21, n)) abort();
            g_sr_runner_event_mask = 0;
            if (scanout_matrix_span(snes, state, &plan, 21, 1) || captured_rows) abort();
            // Limit the span just before an interrupt or exhaust the descriptors.
            unsigned limit = (kind == 3 || kind == 7) && n > 3 ? n / 2 : n;
            unsigned accepted = limit;
            bool scratch = kind >= 6;
#if SNESRECOMP_ROM_PAGING
            scratch |= kind >= 4 && !snes->cart->rom;
#endif
            if (scratch && accepted > kHdmaScratchRows) accepted = kHdmaScratchRows;
            if (scanout_matrix_span(snes, state, &plan, 21, limit) != accepted ||
                captured_rows != accepted || plan.remaining) abort();
            snes->ppu = expected;
            for (unsigned row = 0; row < accepted; ++row) {
                if (memcmp(captured[row], expected->m7matrix, sizeof captured[row])) abort();
                for (unsigned i = 0; i < 5; ++i) scanout_hdma_line(snes, &ref[i]);
            }
            for (unsigned i = 0; i < 5; ++i)
                if (state[i].table.offset != ref[i].table.offset ||
                    state[i].indirect.offset != ref[i].indirect.offset ||
                    state[i].repeat_count != ref[i].repeat_count) abort();
            if (actual->m7prev != expected->m7prev ||
                memcmp(actual->m7matrix, expected->m7matrix, sizeof actual->m7matrix)) abort();
        }
    }
    PpuScanoutHdma bad = {.mode = kHdmaMode7Pairs | 2u, .b_address = 0x1b,
        .repeat_count = 0x82, .table = scanout_hdma_source(HDMA_ROM,
            sizeof image - 3, image, sizeof image)};
    HdmaMatrixPlan check = {0};
    if (scanout_matrix_span(snes, &bad, &check, 21, 2)) abort();
    bad.table.offset = UINT32_MAX;
    if (scanout_matrix_span(snes, &bad, &check, 21, 2)) abort();
#if SNESRECOMP_ROM_PAGING && SNESRECOMP_ROM_WORD_ACCESS
    if (!snes->cart->rom) {
        /* A repeat split by another channel must read exactly two bytes.
         * The word straddles the one-page cache boundary. */
        PpuScanoutHdma row = bad, *head = &row;
        row.table.offset = 3;
        ppu_reset(actual);
        ppu_reset(expected);
        g_sr_runner_event_mask = 0;
        snes->ppu = actual;
        word_reads = 0;
        scanout_active_hdma_line(snes, &head);
        ppu_write(expected, 0x1b, image[3]);
        ppu_write(expected, 0x1b, image[4]);
        if (word_reads != 1 || row.repeat_count != 0x81 || row.table.offset != 5 ||
            actual->m7prev != expected->m7prev ||
            actual->m7matrix[0] != expected->m7matrix[0]) abort();
    }
#endif
    /* Don't read past WRAM or apply a matrix span to the centre registers.
     * A paired ROM source also remains on the scalar walker. */
    snes->ppu = actual;
    bad.mode = kHdmaMode7Pairs | 3u;
    bad.table.offset = 0;
    if (scanout_matrix_span(snes, &bad, &check, 21, 2)) abort();
    bad.table = scanout_hdma_source(HDMA_WRAM, sizeof ram - 7, ram, sizeof ram);
    if (scanout_matrix_span(snes, &bad, &check, 21, 2)) abort();
    bad.table.offset--;
    bad.b_address = 0x1e;
    if (scanout_matrix_span(snes, &bad, &check, 21, 2)) abort();
    bad.b_address = 0x1d;
    if (scanout_matrix_span(snes, &bad, &check, 21, 2) != 2 ||
        bad.table.offset != sizeof ram || bad.repeat_count != 0x80) abort();
    g_sr_ppu_scanout_span = NULL;
}
#endif

static void test_matrix_plan(Snes *snes, Ppu *actual, Ppu *expected) {
    /* Mix direct, indirect and idle channels. Two channels touch the same
     * register. Their order and the final shared latch must be preserved. */
    for (unsigned length = 2; length <= 127; ++length) {
        PpuScanoutHdma state[4] = {0}, ref[4];
        for (unsigned i = 0; i < 4; ++i) {
            DmaChannel dma = {.hdmaActive = true, .aBank = 0x7e, .indBank = 0x7e,
                .mode = i == 2 ? 6 : 2, .indirect = i & 1u,
                .bAdr = (uint8_t)(i == 3 ? 0x1b : 0x1b + i)};
            scanout_hdma_init(snes, &state[i], &dma);
            state[i].repeat_count = (uint8_t)(length | (i == 1 ? 0 : 128));
            state[i].table.offset = 0x3001 + i * 256;
            state[i].indirect = scanout_hdma_cursor(snes, 0x7e5000 + i * 256);
            if (i != 3) state[i].next = &state[i + 1];
            ref[i] = state[i];
        }
        ppu_reset(actual);
        ppu_reset(expected);
        HdmaMatrixPlan plan = {0};
        for (unsigned row = 0; row < length; ++row) {
            /* WRAM can change between captures. Observe the next row,
             * expire the plan at a simulated IRQ and resume normally. */
            ram[0x3001 + 2 * row] = (uint8_t)(row + length);
            ram[0x3202 + 2 * row] = (uint8_t)(0xffu - row);
            ram[0x5300 + 2 * row] = (uint8_t)(row ^ 0xa5u);
            ram[0x5301 + 2 * row] = (uint8_t)(row ^ length);
            g_sr_runner_event_mask = row == 5 ? SR_EVENT_MASK_MEMORY_WRITE : 0;
            snes->ppu = actual;
            PpuScanoutHdma *head = state;
            const bool planned = scanout_matrix_line(snes, head, &plan);
            if ((row == 0 && !planned) || (row == 5 && planned)) abort();
            if (!planned) scanout_active_hdma_line(snes, &head);
            if (plan.remaining && (row == 2 || row + 1 == length))
                scanout_matrix_finish(head, &plan);
            snes->ppu = expected;
            for (unsigned i = 0; i < 4; ++i) scanout_hdma_line(snes, &ref[i]);
            if (actual->m7prev != expected->m7prev ||
                memcmp(actual->m7matrix, expected->m7matrix, sizeof actual->m7matrix))
                abort();
            if (!plan.remaining) {
                for (unsigned i = 0; i < 4; ++i) {
                    if (state[i].table.offset != ref[i].table.offset ||
                        state[i].indirect.offset != ref[i].indirect.offset ||
                        state[i].repeat_count != ref[i].repeat_count) abort();
                }
            }
        }
    }
    PpuScanoutHdma p = {.mode = kHdmaMode7Pairs | 2u, .b_address = 0x1b,
        .repeat_count = 0x82, .table = {.space = HDMA_WRAM}};
    HdmaMatrixPlan plan = {0};
    snes->ppu = actual;
    g_sr_runner_event_mask = SR_EVENT_MASK_REGISTER_ACCESS;
    if (scanout_matrix_line(snes, &p, &plan)) abort();
    g_sr_runner_event_mask = 0;
    p.table.offset = sizeof ram - 3;
    if (scanout_matrix_plan(&p, &plan, NULL)) abort();
    p.table.offset = 0;
    p.table.space = HDMA_ROM;
    if (scanout_matrix_plan(&p, &plan, NULL)) abort();
    p.table.space = HDMA_WRAM;
    p.repeat_count = 0x80;
    if (scanout_matrix_plan(&p, &plan, NULL)) abort();
    p.repeat_count = 0x82;
    p.b_address = 0x1f;
    if (scanout_matrix_plan(&p, &plan, NULL)) abort();
    p.b_address = 0x1b;
    p.mode |= 1;
    if (scanout_matrix_plan(&p, &plan, NULL)) abort();
}
#endif

/* Compare continuous DMA into one port with actual register writes,
 * including the state an overlapping CPU access would see afterwards. */
static void check_single_port_dma(Ppu *actual, Ppu *expected) {
    static const uint8_t ports[] = {0x18, 0x19, 0x22};
    static const unsigned lengths[] = {0, 1, 2, 5, 7, 8, 9, 10, 11, 512, 513};
    static SrPpuMode7Packet packet;
    uint8_t src[513];
    uint32_t dirty[128];
    for (unsigned i = 0; i < sizeof src; ++i) src[i] = (uint8_t)(i * 67u + 0xb9u);
    packet.rows = 1;
    g_sr_runner_event_mask = 0;
    for (unsigned r = 0; r < sizeof ports; ++r)
    for (unsigned step = 0; step < 2; ++step)
    for (unsigned vmain = 0; vmain < 16; ++vmain)
    for (unsigned l = 0; l < sizeof lengths / sizeof lengths[0]; ++l) {
        const unsigned n = lengths[l];
        ppu_reset(expected);
        ppu_write(expected, 0x15, (uint8_t)((vmain & 7) | ((vmain & 8) << 4)));
        expected->vramPointer = 0xfffe;
        expected->vram[0x7ffe] = 0xb9b9;
        expected->m7Packet = &packet;
        expected->cgramPointer = 0xff;
        expected->cgramSecondWrite = (vmain & 1) != 0;
        expected->cgramRgbValid = (vmain & 2) != 0;
        expected->cgramBuffer = 0xab;
        *actual = *expected;
        memset(g_sr_ppu_vram_dirty, 0, sizeof dirty);
        g_sr_ppu_cgram_gen = 0;
        for (unsigned i = 0; i < n; ++i) ppu_write(expected, ports[r], src[i * step]);
        const uint32_t gen = g_sr_ppu_cgram_gen;
        memcpy(dirty, g_sr_ppu_vram_dirty, sizeof dirty);
        g_sr_ppu_cgram_gen = 0;
        memset(g_sr_ppu_vram_dirty, 0, sizeof dirty);
        ppu_dmaSingleFast(actual, ports[r], src, n, step);
        if (memcmp(actual, expected, sizeof *actual) ||
            memcmp(dirty, g_sr_ppu_vram_dirty, sizeof dirty) || gen != g_sr_ppu_cgram_gen) {
            fprintf(stderr, "DMA %02x step %u VMAIN %u bytes %u\n", ports[r], step, vmain, n);
            abort();
        }
        actual->m7Packet = expected->m7Packet = NULL;
    }
}

/* Compare mixed 2118/2119 transfers against individual byte writes. A
 * zeroed input tests repeat uploads, a single set byte each possible lane. */
static void check_word_dma(Ppu *actual, Ppu *expected) {
    static const struct {
        uint16_t pos;
        uint32_t length;
        uint8_t vmain, step, offset;
    } cases[] = {
        {0x0000, 0, 0x80, 1, 0}, {0x0000, 16, 0x80, 1, 0},
        {0x7ff8, 50, 0x80, 1, 0}, {0xfff8, 65536, 0x80, 1, 0},
        {0xfffe, 32, 0x80, 1, 0}, {0xfff8, 49, 0x80, 1, 0},
        {0xfff8, 48, 0x80, 1, 1}, {0xfff8, 48, 0x80, 1, 2},
        {0xfff8, 48, 0x80, 0, 0}, {0xfff8, 48, 0x84, 1, 0},
        {0xfff8, 48, 0x81, 1, 0}, {0xfff8, 48, 0x00, 1, 0},
        /* Overlapping VRAM source four bytes behind destination. */
        {0x0008, 48, 0x80, 1, 12},
    };
    static _Alignas(4) uint8_t data[65536];
    static SrPpuMode7Packet packet;
    uint32_t dirty[128];
    packet.rows = 1;
    g_sr_runner_event_mask = 0;
    for (unsigned k = 0; k < sizeof cases / sizeof cases[0]; ++k)
    for (unsigned pattern = 0; pattern <= 17; ++pattern) {
        const unsigned n = cases[k].length, step = cases[k].step, offset = cases[k].offset;
        const bool overlap = offset == 12;
        ppu_reset(expected);
        ppu_write(expected, 0x15, cases[k].vmain);
        expected->vramPointer = cases[k].pos;
        expected->m7Packet = &packet;
        memset(data, 0, n + offset);
        if (pattern == 17) {
            for (unsigned i = 0; i < n + offset; ++i) data[i] = (uint8_t)(i * 67u + 0xb9u);
        } else if (pattern) {
            data[offset + pattern - 1u] = 0x5a;
        }
        if (overlap) memcpy(expected->vram, data, n + offset);
        *actual = *expected;
        const uint8_t *src = (overlap ? (uint8_t *)expected->vram : data) + offset;
        memset(g_sr_ppu_vram_dirty, 0, sizeof dirty);
        g_sr_ppu_vram_dirty[0] = 0x80;
        for (unsigned i = 0; i < n; ++i) ppu_write(expected, 0x18 + (i & 1), src[i * step]);
        memcpy(dirty, g_sr_ppu_vram_dirty, sizeof dirty);
        memset(g_sr_ppu_vram_dirty, 0, sizeof dirty);
        g_sr_ppu_vram_dirty[0] = 0x80;
        src = (overlap ? (uint8_t *)actual->vram : data) + offset;
        ppu_dmaVramFast(actual, src, n, step);
        if (memcmp(actual, expected, sizeof *actual) ||
            memcmp(dirty, g_sr_ppu_vram_dirty, sizeof dirty)) {
            fprintf(stderr, "VRAM DMA case %u pattern %u\n", k, pattern);
            abort();
        }
        actual->m7Packet = expected->m7Packet = NULL;
    }
}

/* An adapter's rows against a plain copy into an array: random pictures in
 * three sources, sent to places that repeat, overlap and share a kilobyte,
 * with register writes in between. Every chunk that changes must be
 * marked, and no other. */
enum { ROW_PERIOD = 96, ROW_BYTES = ROW_PERIOD * 24 };
static _Alignas(4) uint8_t row_data[3][ROW_BYTES];
static SrDmaRows row_hint[3];

static bool row_source(const uint8_t *src, uint32_t bytes, SrDmaRows *rows) {
    for (unsigned k = 0; k < 3; ++k)
        if (src == row_data[k] && bytes == ROW_BYTES) {
            *rows = row_hint[k];
            return true;
        }
    return false;
}

static uint32_t row_seed = 0x51f0c0deu;
static unsigned row_random(unsigned n) {
    row_seed = row_seed * 1664525u + 1013904223u;
    return (row_seed >> 8) % n;
}

static void check_row_dma(Ppu *actual) {
    static const uint16_t places[] = {0x0000, 0x0480, 0x0900, 0x0200, 0x7b80, 0x7c00, 0x0484};
    static uint16_t model[0x8000];
    uint32_t dirty[128];
    ppu_reset(actual);
    ppu_write(actual, 0x15, 0x80);
    for (unsigned i = 0; i < 0x8000u; ++i) actual->vram[i] = model[i] = (uint16_t)(i * 40503u);
    g_sr_dma_rows = row_source;
    for (unsigned round = 0; round < 40000; ++round) {
        const unsigned k = row_random(3);
        if (row_random(3)) {
            const unsigned from = row_random(ROW_PERIOD + 1);
            const unsigned to = row_random(4) ? row_random(ROW_PERIOD + 1) : 0u;
            row_hint[k] = (SrDmaRows){ROW_PERIOD, (uint16_t)from, (uint16_t)to};
            for (unsigned i = 0; i < ROW_BYTES; ++i)
                row_data[k][i] = i % ROW_PERIOD >= from && i % ROW_PERIOD < to ? (uint8_t)row_random(4) : 0u;
        }
        const uint16_t at = places[row_random(round & 64u ? 2u : sizeof places / sizeof *places)];
        memset(dirty, 0, sizeof dirty);
        for (unsigned i = 0; i < ROW_BYTES; i += 2) {
            const unsigned index = (at + i / 2u) & 0x7fffu;
            const uint16_t word = (uint16_t)(row_data[k][i] | row_data[k][i + 1] << 8);
            if (model[index] != word) dirty[index >> 8] |= 1u << (index >> 3 & 31u);
            model[index] = word;
        }
        memset(g_sr_ppu_vram_dirty, 0, sizeof dirty);
        actual->vramPointer = at;
        ppu_dmaVramFast(actual, row_data[k], ROW_BYTES, 1);
        if (memcmp(actual->vram, model, sizeof model) || memcmp(dirty, g_sr_ppu_vram_dirty, sizeof dirty) ||
            actual->vramPointer != (uint16_t)(at + ROW_BYTES / 2u)) {
            fprintf(stderr, "row DMA round %u to %04x\n", round, at);
            abort();
        }
        if (!row_random(6)) {
            const unsigned index = row_random(0x1000u);
            actual->vramPointer = (uint16_t)index;
            ppu_write(actual, 0x18, (uint8_t)round);
            ppu_write(actual, 0x19, (uint8_t)k);
            model[index] = (uint16_t)((round & 0xffu) | k << 8);
        }
    }
    g_sr_dma_rows = NULL;
}

static uint8_t chip_read(Dsp1 *chip, bool status) {
    (void)chip;
    return status ? 0x80 : 0x35;
}

static void check_chip_cursor(void) {
    const Dsp1Ops ops = {.read = chip_read};
    Cart cart = {.type = SR_CART_MAPPING_LOROM, .chip = SR_CART_CHIP_DSP1,
                 .romSize = sizeof image, .rom = image,
                 .dsp1_ops = &ops, .dsp1 = (Dsp1 *)(void *)&cart};
    Snes snes = {.cart = &cart};
    HdmaCursor src = scanout_hdma_cursor(&snes, 0xbfbfff);
    uint8_t v;
    if (scanout_hdma_span(&snes, &src, 2) ||
        !scanout_hdma_read(&snes, &src, &v) || v != 0x35 ||
        !scanout_hdma_read(&snes, &src, &v) || v != 0x80) abort();
}

#if defined(SNESRECOMP_HAS_PPU_LINE_GENERATION)
static void check_line_generation(Snes *snes) {
    Ppu *p = snes->ppu;
    ppu_reset(p);
    g_sr_runner_event_mask = 0;
    const uint8_t pairs[] = {0x84, 0xab, 0x03, 0xab, 0xff, 0xac, 0xff, 0xac, 0xff, 0};
    memcpy(ram + 0x1200, pairs, sizeof pairs);
    DmaChannel channel = {.hdmaActive = true, .aBank = 0x7e, .aAdr = 0x1200,
                          .mode = 2, .bAdr = 0x0f};
    PpuScanoutHdma state;
    scanout_hdma_init(snes, &state, &channel);
    const uint32_t raw = g_sr_ppu_reg_gen;
    uint32_t regs = sr_ppu_line_register_generation();
    uint32_t line = sr_ppu_line_generation();
    scanout_hdma_line(snes, &state);
    if (p->hScroll[1] != 0x3ab || sr_ppu_line_generation() != line + 2u ||
        sr_ppu_line_register_generation() != regs + 2u) abort();
    regs = sr_ppu_line_register_generation();
    line = sr_ppu_line_generation();
    /* The high six bits do not reach BG2HOFS, but both latches must change. */
    scanout_hdma_line(snes, &state);
    if (g_sr_ppu_reg_gen != raw + 4u || p->hScroll[1] != 0x3ab ||
        p->scrollPrev != 0xff || p->scrollPrev2 != 0xff) abort();
#if SNESRECOMP_HDMA_WORD_WRITES && !defined(SNESRECOMP_PPUW_STATS)
    if (sr_ppu_line_generation() != line || sr_ppu_line_register_generation() != regs) abort();
#else
    if (sr_ppu_line_generation() != line + 2u || sr_ppu_line_register_generation() != regs + 2u) abort();
#endif
    /* A real window change in the same line must reach the window
     * comparison even when an invisible scroll rewrite was discounted. */
    line = sr_ppu_line_generation();
    regs = sr_ppu_line_register_generation();
    ppu_writeLineRegister(p, 0x27, 63);
    if (sr_ppu_line_generation() != line + 1u || sr_ppu_line_register_generation() != regs) abort();
    line = sr_ppu_line_generation();
    scanout_hdma_line(snes, &state);
    if (p->hScroll[1] != 0x3ac || sr_ppu_line_generation() != line + 2u) abort();
    /* Register observation forces both writes through the ordinary bus. */
    event_count = 0;
    g_sr_runner_event_mask = SR_EVENT_MASK_REGISTER_ACCESS;
    scanout_hdma_line(snes, &state);
    g_sr_runner_event_mask = 0;
    if (event_count != 2 || sr_ppu_line_generation() != line + 4u ||
        sr_ppu_line_register_generation() != regs + 4u || g_sr_ppu_reg_gen != raw + 8u) abort();

    /* Each bound has its own repeated-write discount. Exercise both
     * bounds repeating, either repeating and both changing. */
    static const uint8_t bounds[] = {0x84, 10, 20, 30, 20, 30, 40, 50, 60};
    memcpy(ram + 0x1200, bounds, sizeof bounds);
    channel.mode = 1;
    for (uint8_t address = 0x26; address <= 0x28; address += 2) {
        channel.bAdr = address;
        scanout_hdma_init(snes, &state, &channel);
        ppu_write(p, address, 10);
        ppu_write(p, address + 1u, 20);
        const uint32_t windows = g_sr_ppu_window_gen;
        regs = sr_ppu_line_register_generation();
        line = sr_ppu_line_generation();
        const unsigned changes[] = {0, 1, 2, 4};
        for (unsigned i = 0; i < 4; ++i) {
            scanout_hdma_line(snes, &state);
            if (g_sr_ppu_window_gen != windows + 2u * (i + 1u) ||
                sr_ppu_line_register_generation() != regs ||
                sr_ppu_line_generation() != line + changes[i]) abort();
        }
    }

    for (uint8_t address = 0x26; address <= 0x29; ++address) {
        ppu_write(p, address, 83);
        const uint32_t windows = g_sr_ppu_window_gen;
        regs = sr_ppu_line_register_generation();
        line = sr_ppu_line_generation();
        if (!ppu_writeLineRegister(p, address, 83) ||
            g_sr_ppu_window_gen != windows + 1u || sr_ppu_line_generation() != line) abort();
        ppu_write(p, 0x2c, 0x03);
        ppu_writeLineRegister(p, address, 83);
        if (sr_ppu_line_generation() != line + 1u) abort();
        ppu_writeLineRegister(p, address, 84);
        ppu_writeLineRegister(p, address, 83);
        if (g_sr_ppu_window_gen != windows + 4u || sr_ppu_line_generation() != line + 3u ||
            sr_ppu_line_register_generation() != regs + 1u) abort();
    }
}
#endif

#if SNESRECOMP_HDMA_CLOCKS
/* Alternate $01/$81 descriptors and interleave direct/indirect channels.
 * A reload settles the previous row, and finish must charge the last one
 * exactly once even when scanout ends before reading the terminator. */
static void check_single_row_clocks(Snes *snes) {
    static const unsigned lengths[8] = {1, 2, 2, 4, 4, 4, 2, 4};
    for (unsigned mode = 0; mode < 8; ++mode) {
        PpuScanoutHdma state[SR_DMA_CHANNEL_COUNT] = {0};
        DmaChannel ch = {.hdmaActive = true, .aBank = 0x7e, .aAdr = 0x3000,
                         .indBank = 0x7e, .bAdr = 0x26, .mode = mode};
        unsigned direct = 0x3000, indirect = 0x4000;
        for (unsigned i = 0; i <= SR_PPU_NATIVE_HEIGHT; ++i) {
            ram[direct] = i & 1u ? 1u : 0x81u;
            direct += 1u + lengths[mode];
            ram[indirect++] = i & 1u ? 0x81u : 1u;
            ram[indirect++] = 0;
            ram[indirect++] = 0x50;
        }
        scanout_clock_begin();
        scanout_hdma_init(snes, state, &ch);
        ch.indirect = true;
        ch.aAdr = 0x4000;
        scanout_hdma_init(snes, state + 1, &ch);
        state[0].next = state + 1;
        PpuScanoutHdma *head = state;
        for (unsigned i = 0; i <= SR_PPU_NATIVE_HEIGHT; ++i) {
            scanout_active_hdma_line(snes, &head);
            if (state[0].clock_line != i || state[1].clock_line != i) abort();
        }
        scanout_clock_finish(state);
        for (unsigned i = 0; i <= SR_PPU_NATIVE_HEIGHT; ++i) {
            const unsigned sync_and_slots = 18u + 8u + 24u;
            const unsigned setup = i ? 0u : sync_and_slots;
            if (hdma_clocks[i] != setup + sync_and_slots + 16u * lengths[mode]) abort();
        }
    }
}

static void check_hdma_clocks(Snes *snes) {
    check_single_row_clocks(snes);
    PpuScanoutHdma state[SR_DMA_CHANNEL_COUNT] = {0};
    DmaChannel direct = {.hdmaActive=true, .aBank=0x7e, .aAdr=0x2000, .bAdr=0x26};
    DmaChannel indirect = {.hdmaActive=true, .aBank=0x7e, .aAdr=0x2100,
        .indirect=true, .indBank=0x7e, .bAdr=0x1b, .mode=2};
    const uint8_t table[] = {3, 11, 0x82, 12, 13, 0};
    const uint8_t pointers[] = {0x82, 0, 0x22, 0};
    memcpy(ram + direct.aAdr, table, sizeof table);
    memcpy(ram + indirect.aAdr, pointers, sizeof pointers);
    scanout_clock_begin();
    scanout_hdma_init(snes, state, &direct);
    scanout_hdma_init(snes, state + 1, &indirect);
    state[0].next = state + 1;
    PpuScanoutHdma *head = state;
    for (unsigned i = 0; i < 6; ++i) scanout_active_hdma_line(snes, &head);
    scanout_clock_finish(state);
    /* Both channels share sync. Only channel two reloads an indirect pointer. */
    const uint16_t expected[SR_PPU_NATIVE_HEIGHT + 1u] = {108, 66, 26, 34, 34};
    if (head || memcmp(expected, hdma_clocks, sizeof expected)) abort();

    /* A descriptor of $80 writes once. The last run is clipped by scanout,
     * so it must not pay for an indirect reload at the bottom. */
    const uint8_t clipped[] = {0x80, 0, 0x22, 127, 0, 0x22};
    memcpy(ram + indirect.aAdr, clipped, sizeof clipped);
    scanout_clock_begin();
    scanout_hdma_init(snes, state, &indirect);
    head = state;
    for (unsigned i = 0; i <= SR_PPU_NATIVE_HEIGHT; ++i) scanout_active_hdma_line(snes, &head);
    scanout_clock_finish(state);
    for (unsigned i = 0; i <= SR_PPU_NATIVE_HEIGHT; ++i) {
        unsigned cost = 26u + (!i ? 42u : 0u);
        if (!i || i == 127u || i == 128u) cost += 16u;
        if (hdma_clocks[i] != cost) abort();
    }

    /* Only one of two bytes is readable on the very last WRAM address. */
    direct.aBank = 0x7f;
    direct.aAdr = 0xfffe;
    direct.mode = 2;
    ram[0x1fffe] = 0x84;
    scanout_clock_begin();
    scanout_hdma_init(snes, state, &direct);
    head = state;
    scanout_active_hdma_line(snes, &head);
    scanout_clock_finish(state);
    if (head || hdma_clocks[0] != 60u || hdma_clocks[1]) abort();

    /* The second window bound is beyond the end of WRAM. Even the
     * $81 descriptor must charge only the byte read and no reload. */
    const uint8_t tail[] = {0x81, 0xff, 0xff, 0};
    memcpy(ram + indirect.aAdr, tail, sizeof tail);
    indirect.indBank = 0x7f;
    indirect.mode = 1;
    indirect.bAdr = 0x26;
    ram[0x1ffff] = 36;
    snes->ppu->window1right = 170;
    scanout_clock_begin();
    scanout_hdma_init(snes, state, &indirect);
    head = state;
    scanout_active_hdma_line(snes, &head);
    scanout_clock_finish(state);
    if (head || hdma_clocks[0] != 76u || hdma_clocks[1] ||
        snes->ppu->window1left != 36 || snes->ppu->window1right != 170) abort();

    /* A held estimate survives scanouts with other descriptors, which still
     * transfer. A request only takes effect at the next scanout. */
    hdma_clocks_hold = true;
    for (unsigned held = 0; held < 2; ++held) {
        const uint8_t moved[] = {1, (uint8_t)(40u + held), 0x82, 50, 60, 0};
        direct = (DmaChannel){.hdmaActive=true, .aBank=0x7e, .aAdr=0x2000, .bAdr=0x26};
        memcpy(ram + direct.aAdr, moved, sizeof moved);
        scanout_clock_begin();
        scanout_hdma_init(snes, state, &direct);
        head = state;
        scanout_active_hdma_line(snes, &head);
        if (snes->ppu->window1left != 40u + held) abort();
        for (unsigned i = 1; i < 6; ++i) scanout_active_hdma_line(snes, &head);
        scanout_clock_finish(state);
        if (head || snes->ppu->window1left != 60 || hdma_clocks[0] != 76u || hdma_clocks[1]) abort();
    }
    hdma_clocks_hold = false;
    if (!hdma_clocks_held) abort();
    memset(state, 0, sizeof state);

    scanout_clock_begin();
    scanout_clock_finish(state);
    for (unsigned i = 0; i <= SR_PPU_NATIVE_HEIGHT; ++i)
        if (hdma_clocks[i]) abort();
}
#endif

#if SR_HDMA_HAS_STABLE_SPANS
static unsigned stable_rows;
static bool stable_accept;
static bool capture_stable(const Ppu *ppu, int line, unsigned rows,
                           const uint8_t *const streams[4]) {
    if (line != 1 || streams[0] || streams[1] || streams[2] || streams[3] ||
        ppu->hScroll[1] != 0x234 || ppu->scrollPrev != 0xc2 ||
        ppu->scrollPrev2 != 0xc2) abort();
    if (stable_accept) stable_rows = rows;
    return stable_accept;
}

static void check_stable_spans(Snes *snes) {
    Ppu *ppu = snes->ppu;
    g_sr_ppu_scanout_span = capture_stable;
    for (unsigned n = 2; n <= 127; ++n) {
        /* One changing window, BG2 scroll with nonzero high latch bits,
         * and a channel waiting out a long descriptor. The next visible
         * change, an IRQ limit or that wait may end the common prefix. */
        const uint8_t window = n & 1u ? 0x26u : 0x28u;
        DmaChannel dma[] = {
            {.hdmaActive=true,.aBank=0x7e,.aAdr=0x2001,.mode=n & 2u ? 6u : 2u,.bAdr=0x0f},
            {.hdmaActive=true,.aBank=0x7e,.aAdr=0x3000,.mode=1,.bAdr=window},
            {.hdmaActive=true,.aBank=0x7e,.aAdr=0x4000,.mode=0,.bAdr=0x2c}
        };
        for (unsigned i = 0; i <= 128; ++i) {
            uint8_t *s = ram + dma[0].aAdr + 3u*i, *w = ram + dma[1].aAdr + 3u*i;
            s[0] = i & 1u ? 1 : 0x81; s[1] = 0x34; s[2] = 0xc2;
            w[0] = i & 1u ? 0x81 : 1; w[1] = 11; w[2] = 230;
        }
        const unsigned boundary = 3u * (n + 1u);
        unsigned limit = 200;
        ram[0x4000] = 0x80; ram[0x4001] = 3;
        switch (n % 6u) {
        case 0: ram[dma[0].aAdr + boundary + 2u] ^= 0x40; break; /* latch only */
        case 1: ram[dma[1].aAdr + boundary + 1u]++; break;
        case 2: ram[dma[0].aAdr + boundary] = 0; break;
        case 3: ram[dma[1].aAdr + boundary] = 0x83; break;
        case 4: limit = n; break;
        case 5: ram[0x4000] = n+1u; break;
        }
        PpuScanoutHdma state[SR_DMA_CHANNEL_COUNT] = {0}, reference[SR_DMA_CHANNEL_COUNT];
#if SNESRECOMP_HDMA_CLOCKS
        uint16_t clocks[SR_PPU_NATIVE_HEIGHT+1];
#endif
        for (unsigned fast = 0; fast <= 1; ++fast) {
            ppu_reset(ppu);
#if SNESRECOMP_HDMA_CLOCKS
            scanout_clock_begin();
#endif
            for (unsigned i = 0; i < 3; ++i) {
                scanout_hdma_init(snes, state+i, dma+i);
                if (i) state[i-1].next = state+i;
            }
            PpuScanoutHdma *head = state;
            scanout_active_hdma_line(snes, &head);
            const uint32_t regs = g_sr_ppu_reg_gen, windows = g_sr_ppu_window_gen;
            const uint32_t line = sr_ppu_line_generation(), scroll = sr_ppu_line_register_generation();
            if (fast) {
                stable_rows = 0;
                stable_accept = false;
                if (scanout_stable_span(snes, head, 1, limit)) abort();
                stable_accept = true;
                g_sr_runner_event_mask = SR_EVENT_MASK_REGISTER_ACCESS;
                if (scanout_stable_span(snes, head, 1, limit)) abort();
                g_sr_runner_event_mask = SR_EVENT_MASK_MEMORY_WRITE;
                if (scanout_stable_span(snes, head, 1, limit)) abort();
                g_sr_runner_event_mask = 0;
                const PpuScanoutHdma original = state[1];
                state[1].mode |= kHdmaIndirect;
                if (scanout_stable_span(snes, head, 1, limit)) abort();
                state[1] = original;
                state[1].table.space = HDMA_CHIP;
                if (scanout_stable_span(snes, head, 1, limit)) abort();
                state[1] = original;
                state[1].table.offset = kSnesWramSize-5u;
                if (scanout_stable_span(snes, head, 1, limit)) abort();
                state[1] = original;
                if (stable_rows || scanout_stable_span(snes, head, 1, limit) != n ||
                    stable_rows != n) abort();
            } else {
                for (unsigned i = 0; i < n; ++i) scanout_active_hdma_line(snes, &head);
            }
            if (g_sr_ppu_reg_gen != regs + 2u*n || g_sr_ppu_window_gen != windows + 2u*n ||
                sr_ppu_line_generation() != line || sr_ppu_line_register_generation() != scroll ||
                ppu->hScroll[1] != 0x234 || ppu->scrollPrev != 0xc2 || ppu->scrollPrev2 != 0xc2 ||
                (window==0x26 ? ppu->window1left : ppu->window2left) != 11 ||
                (window==0x26 ? ppu->window1right : ppu->window2right) != 230) abort();
            if (!fast) memcpy(reference, state, sizeof state);
            else if (memcmp(reference, state, sizeof state)) abort();
#if SNESRECOMP_HDMA_CLOCKS
            scanout_clock_finish(state);
            if (!fast) memcpy(clocks, hdma_clocks, sizeof clocks);
            else if (memcmp(clocks, hdma_clocks, sizeof clocks)) abort();
#endif
        }
    }
    g_sr_ppu_scanout_span = NULL;
}
#endif

static int exercise(void) {
    check_chip_cursor();
    static const uint8_t lengths[8] = {1,2,2,4,4,4,2,4};
    static const uint8_t offsets[8][4] = {{0},{0,1},{0,0},{0,0,1,1},
                                        {0,1,2,3},{0,1,0,1},{0,0},{0,0,1,1}};
    static const uint8_t regs[] = {0x0f,0x1b,0x1c,0x1d,0x1e,0x1f,0x20,0x21,0x26,0x28};
    Ppu *actual = ppu_init(), *expected = ppu_init();
    Cart cart = {.type=SR_CART_MAPPING_HIROM, .rom=image, .romSize=sizeof image};
    Snes snes = {.ram=ram, .cart=&cart, .ppu=actual};
    if (!actual || !expected) abort();
#if SNESRECOMP_HDMA_CLOCKS
    check_hdma_clocks(&snes);
#endif
#if SR_HDMA_HAS_STABLE_SPANS
    check_stable_spans(&snes);
#endif
    check_single_port_dma(actual, expected);
    check_word_dma(actual, expected);
    check_row_dma(actual);
#if defined(SNESRECOMP_HAS_PPU_LINE_GENERATION)
    check_line_generation(&snes);
#endif
    unsigned cases=0;
    for (unsigned storage=0; storage<3; ++storage) {
#if !SNESRECOMP_ROM_PAGING
        if (storage==2) continue;
#else
        cart.rom = storage==2 ? NULL : image;
#endif
        for (unsigned indirect=0; indirect<2; ++indirect)
        for (unsigned mode=0; mode<8; ++mode)
        for (unsigned ri=0; ri<sizeof regs; ++ri)
        for (unsigned observe=0; observe<4; ++observe)
        for (unsigned sample=0; sample<32; ++sample) {
            uint8_t *data = storage ? image : ram;
            const uint16_t table = (sample & 1u) ? 0x8ffeu : 0x8ffdu;
            const uint16_t payload = indirect ? 0x9fffu : table+1u;
            uint8_t bytes[4];
            for (unsigned i=0; i<4; ++i) bytes[i]=(uint8_t)(sample*53u+i*79u);
            data[table]=0x81u;
            if (indirect) {data[table+1]=payload & 255u; data[table+2]=payload >> 8;}
            memcpy(data+payload,bytes,lengths[mode]);
            data[table+(indirect?3u:1u+lengths[mode])]=0;
#if SNESRECOMP_ROM_PAGING
            page=UINT32_MAX;
#endif
            g_sr_runner_event_mask=0;
            ppu_reset(actual); ppu_reset(expected);
            /* Non-default latches, palette pointer wrap, and matrix signs. */
            const uint8_t setup[][2]={{0x1b,0x97},{0x1f,0xea},{0x10,0x49},{0x21,0xff},{0x22,0xad}};
            for (unsigned i=0;i<sizeof setup/sizeof setup[0];++i) {
                ppu_write(actual,setup[i][0],setup[i][1]);
                ppu_write(expected,setup[i][0],setup[i][1]);
            }
            for (unsigned i=0;i<lengths[mode];++i) ppu_write(expected,regs[ri]+offsets[mode][i],bytes[i]);
            DmaChannel channel={0};
            channel.hdmaActive=true; channel.aBank=storage?0xc0:0x7e;
            channel.aAdr=table; channel.indBank=channel.aBank;
            channel.indirect=indirect!=0; channel.mode=mode; channel.bAdr=regs[ri];
            PpuScanoutHdma state;
            scanout_hdma_init(&snes,&state,&channel);
            g_sr_runner_event_mask=observe==1 ? SR_EVENT_MASK_REGISTER_ACCESS :
                observe>=2 ? SR_EVENT_MASK_MEMORY_WRITE : 0;
            enable_observer_on_palette_write=observe==3;
            memory_count=event_count=0;
            scanout_hdma_line(&snes,&state);
            if (memcmp(actual->m7matrix,expected->m7matrix,sizeof actual->m7matrix) ||
                actual->m7prev!=expected->m7prev ||
                memcmp(actual->hScroll,expected->hScroll,sizeof actual->hScroll) ||
                memcmp(actual->vScroll,expected->vScroll,sizeof actual->vScroll) ||
                actual->scrollPrev!=expected->scrollPrev || actual->scrollPrev2!=expected->scrollPrev2 ||
                memcmp(actual->cgram,expected->cgram,sizeof actual->cgram) ||
                actual->cgramPointer!=expected->cgramPointer ||
                actual->cgramSecondWrite!=expected->cgramSecondWrite ||
                actual->window1left!=expected->window1left || actual->window1right!=expected->window1right ||
                actual->window2left!=expected->window2left || actual->window2right!=expected->window2right ||
                actual->cgramBuffer!=expected->cgramBuffer) {
                fprintf(stderr,"HDMA mismatch storage=%u indirect=%u mode=%u reg=%02x observer=%u sample=%u\n",
                        storage,indirect,mode,regs[ri],observe,sample); return 1;
            }
            if (observe==1) {
                if(event_count!=lengths[mode]) abort();
                for (unsigned i=0;i<event_count;++i)
                    if(event_address[i]!=0x2100u+regs[ri]+offsets[mode][i] || event_value[i]!=bytes[i]) abort();
            }
            if (observe==0 && event_count) abort();
            if (observe==3 && memory_count && !event_count) abort();
            if (state.repeat_count!=0x80u) abort();
            ++cases;
        }
    }
    /* Compare the active-list fast path with a full descriptor walk, including
     * no-transfer rows, the 0x80 boundary, and live observer changes. */
    for (unsigned mode = 2; mode < 8; ++mode) {
        if (!(mode & 2u)) continue;
        for (unsigned indirect = 0; indirect < 2; ++indirect) {
            DmaChannel dma = {.hdmaActive=true, .aBank=0x7e, .aAdr=0x2000,
                .indBank=0x7e, .indirect=indirect, .mode=mode, .bAdr=0x1b};
            memset(ram, 0, sizeof ram);
            ram[0x2000] = 0x84;
            const unsigned base = indirect ? 0x2100 : 0x2001;
            if (indirect) ram[0x2002] = 0x21;
            for (unsigned i = 0; i < 4u * lengths[mode]; ++i) ram[base + i] = 19u * i + 3u;
            ram[indirect ? 0x2003 : base + 4u * lengths[mode]] = 3;
            PpuScanoutHdma state, ref;
            scanout_hdma_init(&snes, &state, &dma);
            scanout_hdma_init(&snes, &ref, &dma);
            PpuScanoutHdma *head = &state;
            ppu_reset(actual);
            ppu_reset(expected);
            for (unsigned line = 0; line < 8; ++line) {
                g_sr_runner_event_mask = line == 2 ? SR_EVENT_MASK_REGISTER_ACCESS : 0;
                event_count = 0;
                snes.ppu = actual;
                scanout_active_hdma_line(&snes, &head);
                if (event_count != (line == 2 ? lengths[mode] : 0)) abort();
                event_count = 0;
                snes.ppu = expected;
                scanout_hdma_line(&snes, &ref);
                if (actual->m7prev != expected->m7prev ||
                    memcmp(actual->m7matrix, expected->m7matrix, sizeof actual->m7matrix) ||
                    state.repeat_count != ref.repeat_count || state.table.offset != ref.table.offset ||
                    state.indirect.offset != ref.indirect.offset ||
                    (head == NULL) != (ref.table.space == HDMA_NONE)) abort();
                ++cases;
            }
            if (head) abort();
        }
    }
#if SR_HDMA_HAS_MATRIX_PLAN
    test_matrix_plan(&snes, actual, expected);
#if SNESRECOMP_HDMA_MATRIX_SPANS
    test_matrix_span(&snes, actual, expected);
#if SNESRECOMP_ROM_PAGING
    cart.rom = image;
    test_matrix_span(&snes, actual, expected);
#endif
#endif
#endif
    ppu_free(actual);ppu_free(expected);
    printf("HDMA storage equivalence: %u cases, paging=%d\n",cases,SNESRECOMP_ROM_PAGING);
    return 0;
}
int main(void) { return exercise(); }
