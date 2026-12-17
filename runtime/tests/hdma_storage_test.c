/* Compare the actual scanline transfer with individual ppu_write calls.
 * The same fixture is compiled with paging on and off. No ROM is needed. */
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

static void test_matrix_span(Snes *snes, Ppu *actual, Ppu *expected) {
    g_sr_ppu_scanout_span = capture_span;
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

static int exercise(void) {
    check_chip_cursor();
    static const uint8_t lengths[8] = {1,2,2,4,4,4,2,4};
    static const uint8_t offsets[8][4] = {{0},{0,1},{0,0},{0,0,1,1},
                                        {0,1,2,3},{0,1,0,1},{0,0},{0,0,1,1}};
    static const uint8_t regs[] = {0x0f,0x1b,0x1c,0x1d,0x1e,0x1f,0x20,0x21};
    Ppu *actual = ppu_init(), *expected = ppu_init();
    Cart cart = {.type=SR_CART_MAPPING_HIROM, .rom=image, .romSize=sizeof image};
    Snes snes = {.ram=ram, .cart=&cart, .ppu=actual};
    if (!actual || !expected) abort();
    check_single_port_dma(actual, expected);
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
