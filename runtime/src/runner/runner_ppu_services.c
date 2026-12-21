#include "runner_internal.h"
#include "runner_hdma_internal.h"
#include "snesrecomp/platform_hooks.h"

#include "snesrecomp/game/runtime_constants.h"
#include "snes/cart.h"
#include "snes/cart_map_internal.h"
#include "snes/dma.h"
#include "snes/ppu.h"
#include "snes/snes.h"
#include "support/sha256.h"

#include <stdint.h>
#include <string.h>

static void presentation_u16(Sha256Context *sha, uint16_t value) {
    uint8_t bytes[2] = {(uint8_t)value, (uint8_t)(value >> 8)};
    sha256_update(sha, bytes, sizeof(bytes));
}

static void presentation_u32(Sha256Context *sha, uint32_t value) {
    uint8_t bytes[4] = {
        (uint8_t)value, (uint8_t)(value >> 8),
        (uint8_t)(value >> 16), (uint8_t)(value >> 24),
    };
    sha256_update(sha, bytes, sizeof(bytes));
}

static void presentation_u64(Sha256Context *sha, uint64_t value) {
    uint8_t bytes[8];
    unsigned index;
    for (index = 0u; index < sizeof(bytes); ++index)
        bytes[index] = (uint8_t)(value >> (index * 8u));
    sha256_update(sha, bytes, sizeof(bytes));
}

static bool capture_presentation_digest(
        const Snes *snes, SrPpuScanoutResult *out_result) {
    static const uint8_t domain[] = "snesrecomp-presentation-v1";
    const Ppu *ppu;
    SrPpuPresentationDigest *digest;
    Sha256Context sha;
    uint32_t width;
    uint32_t height;
    int start_x;
    uint32_t row;
    if (snes == NULL || out_result == NULL || snes->ppu == NULL)
        return false;
    ppu = snes->ppu;
    digest = &out_result->presentation;
    digest->struct_size = SR_PPU_PRESENTATION_DIGEST_V2_SIZE;
    if (ppu->renderBuffer == NULL || ppu->renderPitch == 0u) return false;
    width = SR_PPU_NATIVE_WIDTH + ppu->extraLeftCur + ppu->extraRightCur;
    height = SR_PPU_NATIVE_HEIGHT + ppu->extraTopCur + ppu->extraBottomCur;
    start_x = PpuSurfaceApron(ppu, ppu->renderPitch) +
        ppu->extraLeftRight - ppu->extraLeftCur;
    if (start_x < 0 || width > ppu->renderPitch / sizeof(uint32_t) ||
        (uint64_t)(uint32_t)start_x + width >
            ppu->renderPitch / sizeof(uint32_t) ||
        height > ppu->renderHeight)
        return false;
    sha256_init(&sha);
    sha256_update(&sha, domain, sizeof(domain) - 1u);
    presentation_u32(&sha, SR_PPU_PRESENTATION_SCHEMA_VERSION);
    presentation_u64(&sha, snes->abiFrameCounter);
    presentation_u32(&sha, SR_PPU_PRESENTATION_PIXEL_XRGB8888_LE);
    presentation_u32(&sha, width);
    presentation_u32(&sha, height);
    presentation_u16(&sha, ppu->extraLeftCur);
    presentation_u16(&sha, ppu->extraRightCur);
    presentation_u16(&sha, ppu->extraTopCur);
    presentation_u16(&sha, ppu->extraBottomCur);
    for (row = 0u; row < height; ++row) {
        const uint8_t *source = ppu->renderBuffer +
            (size_t)row * ppu->renderPitch +
            (size_t)start_x * sizeof(uint32_t);
        uint32_t column;
        for (column = 0u; column < width; ++column) {
            uint32_t pixel;
            memcpy(&pixel, source + (size_t)column * sizeof(pixel),
                   sizeof(pixel));
            presentation_u32(&sha, pixel);
        }
    }
    sha256_final(&sha, digest->sha256);
    digest->schema_version = SR_PPU_PRESENTATION_SCHEMA_VERSION;
    digest->frame_counter = snes->abiFrameCounter;
    digest->width_pixels = width;
    digest->height_pixels = height;
    digest->margin_left_pixels = ppu->extraLeftCur;
    digest->margin_right_pixels = ppu->extraRightCur;
    digest->margin_top_pixels = ppu->extraTopCur;
    digest->margin_bottom_pixels = ppu->extraBottomCur;
    digest->pixel_format = SR_PPU_PRESENTATION_PIXEL_XRGB8888_LE;
    out_result->flags |= SR_PPU_SCANOUT_PRESENTATION_DIGEST_VALID;
    return true;
}

#ifdef SNESRECOMP_HDMA_STATS
/* Writes HDMA made to each B-bus register, by low address byte. */
unsigned long long g_sr_hdma_stats[256];
#endif

#if SNESRECOMP_HDMA_CLOCKS
#include "snesrecomp/hdma_clocks.h"
const uint16_t *sr_hdma_line_clocks(void) {
    return hdma_clocks;
}
void sr_hdma_clocks_hold(bool hold) {
    hdma_clocks_hold = hold;
}
#endif

static uint8_t scanout_hdma_mask(const Dma *dma, uint8_t suppress) {
    unsigned mask = 0;
    for (unsigned i = 0; i < SR_DMA_CHANNEL_COUNT; ++i)
        mask |= (unsigned)dma->channel[i].hdmaActive << i;
    return (uint8_t)(mask & ~suppress);
}

/* Armed and still transferring are distinct. A terminated channel stays
 * retired until its enable bit is cleared and set again. Rebuild links
 * in hardware order without rewinding retained direct or indirect cursors. */
static PpuScanoutHdma *scanout_select_hdma(
        Snes *snes, Dma *dma, uint8_t prior, uint8_t enabled, unsigned first_line,
        PpuScanoutHdma scanout[SR_DMA_CHANNEL_COUNT]) {
    PpuScanoutHdma *head = NULL;
    PpuScanoutHdma **tail = &head;
    unsigned index;
    /* The register write already emitted DMA_BEGIN during the IRQ. */
    for (index = 0u; index < SR_DMA_CHANNEL_COUNT; ++index) {
        DmaChannel *channel = &dma->channel[index];
        const unsigned bit = 1u << index;
        if (!(enabled & bit)) {
            if (prior & bit) {
#if SNESRECOMP_HDMA_CLOCKS
                scanout_clock_settle(&scanout[index]);
#endif
                memset(&scanout[index], 0, sizeof(scanout[index]));
            }
            continue;
        }
        if (!(prior & bit)) {
#if SNESRECOMP_HDMA_CLOCKS
            const uint16_t setup = hdma_setup_clocks;
#endif
            scanout_hdma_init(snes, &scanout[index], channel);
#if SNESRECOMP_HDMA_CLOCKS
            if (first_line) {
                /* Keep mid-frame setup off line zero. A populated line
                 * shares the same 18-clock sync with its transfers. */
                hdma_setup_clocks = setup;
                scanout[index].clock_line = (uint8_t)first_line;
                if (!hdma_clocks_held) {
                    if (!hdma_clocks[first_line]) hdma_clocks[first_line] = 18u;
                    hdma_clocks[first_line] += channel->indirect ? 24u : 8u;
                }
            }
#endif
        }
        if (scanout[index].table.space != HDMA_NONE) {
            *tail = &scanout[index];
            tail = &scanout[index].next;
        }
        if (!first_line && sr_runner_event_enabled(SR_EVENT_MASK_DMA)) {
            SrRunnerEvent event = {0};
            event.type = SR_EVENT_DMA_BEGIN;
            event.frame_counter = snes->abiFrameCounter;
            event.flags = SR_EVENT_DMA_HDMA |
                (channel->fromB ? SR_EVENT_DMA_FROM_B_BUS : 0u) |
                (channel->fixed ? SR_EVENT_DMA_FIXED_A_BUS : 0u) |
                (channel->decrement ? SR_EVENT_DMA_DECREMENT_A_BUS : 0u) |
                (channel->indirect ? SR_EVENT_DMA_INDIRECT : 0u);
            event.address = ((uint32_t)channel->aBank << 16) | channel->aAdr;
            event.dma_a_address24 = event.address;
            event.dma_table_address = channel->aAdr;
            event.dma_channel = (uint8_t)index;
            event.dma_mode = channel->mode;
            event.dma_b_address = channel->bAdr;
            event.dma_indirect_bank = channel->indBank;
            event.label = "hdma";
            sr_runner_emit_event(snes, SR_EVENT_MASK_DMA, &event);
        }
    }
    *tail = NULL;
    return head;
}

static void scanout_surface_view_init(
        SrPpuSurfaceView *view, const uint8_t *data, uint32_t pitch,
        uint32_t height, int32_t origin_x, int32_t origin_y) {
    if (view == NULL || data == NULL || pitch == 0u ||
        pitch % sizeof(uint32_t) != 0u || height == 0u)
        return;
    view->flags = SR_PPU_SURFACE_BOUND | SR_PPU_SURFACE_HAS_CONTENT;
    view->pixel_format = SR_PPU_PIXEL_FORMAT_ARGB8888_U32;
    view->data = data;
    view->pitch_bytes = pitch;
    view->byte_size = (uint64_t)pitch * height;
    view->width_pixels = pitch / (uint32_t)sizeof(uint32_t);
    view->height_pixels = height;
    view->origin_x = origin_x;
    view->origin_y = origin_y;
    view->scale = 1u;
}

static void scanout_line_context_init(
        Snes *snes, Ppu *ppu, const PpuScanoutHdma *hdma,
        uint32_t line, uint32_t flags,
        SrPpuScanoutLineContext *context) {
    const SnesRunnerApi *api = sr_runner_get_api(SR_RUNNER_ABI_VERSION);
    const uint32_t rendered_height = (uint32_t)PpuRenderedHeight(ppu);
    unsigned channel;
    memset(context, 0, sizeof(*context));
    context->struct_size = SR_PPU_SCANOUT_LINE_CONTEXT_V2_SIZE;
    context->flags = flags;
    context->lifetime_generation = snes->abiLifetimeGeneration;
    context->line = line;
    context->channel_count = SR_DMA_CHANNEL_COUNT;
    context->state.struct_size = sizeof(context->state);
    (void)api->query_ppu_state(
        sr_runner_handle(snes), &context->state);
    scanout_surface_view_init(
        &context->main_surface, ppu->renderBuffer, ppu->renderPitch,
        rendered_height,
        PpuSurfaceApron(ppu, ppu->renderPitch) + ppu->extraLeftRight,
        PpuVerticalOrigin(ppu));
    scanout_surface_view_init(
        &context->authentic_surface, ppu->authenticRenderBuffer,
        ppu->authenticRenderPitch, rendered_height,
        PpuSurfaceApron(ppu, ppu->authenticRenderPitch) +
            ppu->extraLeftRight,
        PpuVerticalOrigin(ppu));
    for (channel = 0u; channel < SR_DMA_CHANNEL_COUNT; ++channel) {
        const PpuScanoutHdma *source = &hdma[channel];
        SrPpuScanoutHdmaState *target = &context->channels[channel];
        target->flags =
            (source->table.space != HDMA_NONE ? SR_PPU_SCANOUT_HDMA_ACTIVE : 0u) |
            ((source->mode & 0x40u) != 0u
                ? SR_PPU_SCANOUT_HDMA_INDIRECT : 0u);
        target->repeat_count = source->repeat_count;
        target->mode = source->mode & 7u;
        target->b_address = source->b_address;
        target->indirect_bank = source->indirect_bank;
    }
}

/* The V-IRQ at `line`: run the callback, return the next trigger line (-1 = none). */
static int scanout_irq(Snes *snes, const SrPpuScanoutRequest *request, int line) {
    const bool observe_irq =
        sr_runner_event_enabled(SR_EVENT_MASK_INTERRUPT);
    snes->inIrq = true;
    if (observe_irq) {
        sr_runner_emit_interrupt(
            snes, SR_INTERRUPT_IRQ,
            SR_EVENT_INTERRUPT_ENTER |
                SR_EVENT_INTERRUPT_CALLBACK,
            0u, 0u, (int32_t)line,
            "scanout-irq-callback");
    }
    request->irq_callback(request->user_data, (uint32_t)line);
    if (observe_irq) {
        sr_runner_emit_interrupt(
            snes, SR_INTERRUPT_IRQ,
            SR_EVENT_INTERRUPT_EXIT |
                SR_EVENT_INTERRUPT_CALLBACK,
            0u, 0u, (int32_t)line,
            "scanout-irq-callback");
    }
    return snes->vIrqEnabled ? (int)snes->vTimer + 1 : -1;
}

static int scanout_visible_irq(Snes *snes, const SrPpuScanoutRequest *request,
                               int line, uint8_t *armed, PpuScanoutHdma *hdma,
                               PpuScanoutHdma **active) {
    const int trigger = scanout_irq(snes, request, line);
    if ((request->flags & SR_PPU_SCANOUT_IRQ_HDMA) && line < (int)SR_PPU_NATIVE_HEIGHT) {
        const uint8_t enabled = scanout_hdma_mask(snes->dma, (uint8_t)request->hdma_suppress_mask);
        if (*armed != enabled) {
            *active = scanout_select_hdma(snes, snes->dma, *armed, enabled,
                                          (unsigned)line + 1u, hdma);
            *armed = enabled;
        }
    }
    return trigger;
}

SNESRECOMP_HOT_VIDEO(run_ppu_scanout)
static SrResult run_ppu_scanout(
        Snes *snes, const SrPpuScanoutRequest *request,
        const SrPpuBackgroundViewRequest *view,
        SrPpuScanoutResult *out_result) {
    const SnesRunnerApi *api = sr_runner_get_api(SR_RUNNER_ABI_VERSION);
    Ppu *ppu = snes->ppu;
    Dma *dma = snes->dma;
    PpuScanoutHdma hdma[SR_DMA_CHANNEL_COUNT] = {{0}};
    int trigger;
    int line;
    const bool native_view =
        (SrPpuBackgroundView_Flags(view) & SR_PPU_BACKGROUND_VIEW_NATIVE_PAGE) != 0u;
    bool view_ready = view != NULL && !native_view;
    const unsigned guard_count = request->struct_size >= SR_PPU_SCANOUT_REQUEST_BACKGROUND_GUARDS_SIZE
        ? request->background_guard_count : 0;
    const SrPpuBackgroundGuardRequest *guards = guard_count ? request->background_guards : NULL;
    const bool guard_bands = request->struct_size >= SR_PPU_SCANOUT_REQUEST_BACKGROUND_GUARD_BANDS_SIZE;
    bool guards_ready = guard_count != 0;
    if (ppu == NULL || dma == NULL || api == NULL)
        return SR_RESULT_UNAVAILABLE;
#if SNESRECOMP_PPU_HARDWARE_ONLY
    if (!g_sr_ppu_scanout_line) return SR_RESULT_UNAVAILABLE;
#endif
    if (!PpuOutputSurfacesFitGeometry(
            ppu, ppu->extraLeftRight,
            ppu->extraTopCur, ppu->extraBottomCur))
        return SR_RESULT_INVALID_ARGUMENT;

    ppu->backgroundPacket = request->struct_size >= SR_PPU_SCANOUT_REQUEST_BG_PACKET_SIZE
        ? request->background_packet : NULL;
    const uint32_t packet_flags = ppu->backgroundPacket ? ppu->backgroundPacket->request_flags : 0;
    /* Explicit digest captures consume CPU surfaces; preserve that diagnostic
     * contract without restoring duplicate rasterization in normal scanout. */
    if (ppu->backgroundPacket && (request->flags & SR_PPU_SCANOUT_CAPTURE_PRESENTATION_DIGEST))
        ppu->backgroundPacket->request_flags |= SR_PPU_BG_PACKET_VALIDATE_TILES;
    if (ppu->backgroundPacket)
        SrPpuBgPacket_Begin(ppu->backgroundPacket, kPpuXPixels + ppu->extraLeftRight * 2 + kPpuObjApron * 2, kPpuYPixels + ppu->extraTopCur + ppu->extraBottomCur);

    if (sr_runner_event_enabled(SR_EVENT_MASK_FRAME)) {
        sr_runner_emit_frame_boundary(
            snes, SR_EVENT_FRAME_BEGIN | SR_EVENT_FRAME_SCANOUT,
            "scanout-begin");
    }
    snes->diagnosticScanoutObserved = true;
    _Static_assert(SR_DMA_CHANNEL_COUNT == kDmaChannelCount,
                   "scanout HDMA channel count must match the runner");
#if SNESRECOMP_HDMA_CLOCKS
    scanout_clock_begin();
#endif
    uint8_t armed = scanout_hdma_mask(dma, (uint8_t)request->hdma_suppress_mask);
    PpuScanoutHdma *active_hdma = scanout_select_hdma(snes, dma, 0, armed, 0, hdma);

    trigger = snes->vIrqEnabled ? (int)snes->vTimer + 1 : -1;
    for (line = 0; line <= (int)SR_PPU_NATIVE_HEIGHT; ++line) {
        snes_setBeamPosition(snes, 0u, (uint16_t)line);
        if (request->line_callback != NULL) {
            SrPpuScanoutLineContext context;
            scanout_line_context_init(
                snes, ppu, hdma, (uint32_t)line,
                SR_PPU_SCANOUT_LINE_BEFORE, &context);
            request->line_callback(request->user_data, &context);
        }
        ppu_runLine(ppu, line);
        if (line > 0 && view_ready)
            view_ready = PpuRenderBackgroundViewLine(ppu, view, line - 1);
        if (line == 0) {
            for (unsigned i = 0; guards_ready && i < guard_count; ++i)
                if (guards[i].screen_y0 < 0)
                    guards_ready = PpuRenderBackgroundGuardBands(ppu, &guards[i],
                        guard_bands ? request->background_guard_bands[i] : NULL);
            if (request->flags & SR_PPU_SCANOUT_BULK_OBJ_CLEAR)
                PpuPreclearObjOverlay(ppu);
            int margin;
            for (margin = ppu->extraTopCur; margin >= 1; --margin) {
                ppu_runMarginLine(ppu, 1 - margin);
                if (view_ready)
                    view_ready = PpuRenderBackgroundViewLine(ppu, view, -margin);
            }
        }
        scanout_active_hdma_line(snes, &active_hdma);
        if (request->line_callback != NULL) {
            SrPpuScanoutLineContext context;
            scanout_line_context_init(
                snes, ppu, hdma, (uint32_t)line,
                SR_PPU_SCANOUT_LINE_AFTER_HDMA, &context);
            request->line_callback(request->user_data, &context);
        }
        if (line == trigger) trigger = scanout_visible_irq(snes, request, line, &armed, hdma, &active_hdma);
#if defined(SNESRECOMP_PLATFORM_HOOKS)
        /* Headless scanout sink: after line 0, with no line observer and nothing rendered
         * on the CPU, a line is the capture (ppu_runLine would call g_sr_ppu_scanout_line),
         * its HDMA transfers and, on one line, the V-IRQ callback, in the order the loop
         * above runs them. The sink uses its explicit line argument. Retain beam
         * updates at IRQs, at the last line, and while HDMA can notify register
         * or PPU memory observers. IRQs may arm additional channels.
         * HDMA's line-register writes do not use the beam, and visible lines
         * have no vblank edge. */
        if (line == 0 && g_sr_ppu_scanout_line && request->line_callback == NULL &&
            !view_ready && !guards_ready) {
#if SR_HDMA_HAS_MATRIX_PLAN
            HdmaMatrixPlan plan;
            plan.remaining = 0;
#endif
            for (line = 1; line <= (int)SR_PPU_NATIVE_HEIGHT; ++line) {
#if SR_HDMA_HAS_STABLE_SPANS || (SR_HDMA_HAS_MATRIX_PLAN && SNESRECOMP_HDMA_MATRIX_SPANS)
                // Leave the IRQ line and last line to the beam-aware path.
                if (line != trigger) {
                    const int end = trigger > line && trigger < (int)SR_PPU_NATIVE_HEIGHT
                        ? trigger : (int)SR_PPU_NATIVE_HEIGHT;
                    unsigned n = 0;
#if SR_HDMA_HAS_STABLE_SPANS
#if SR_HDMA_HAS_MATRIX_PLAN
                    if (!plan.remaining)
#endif
                        n = scanout_stable_span(snes, active_hdma, line, (unsigned)(end - line));
#endif
#if SR_HDMA_HAS_MATRIX_PLAN && SNESRECOMP_HDMA_MATRIX_SPANS
                    if (!n && !plan.remaining)
                        n = scanout_matrix_span(snes, active_hdma, &plan, line,
                                                (unsigned)(end - line));
#endif
                    if (n) {
                        line += (int)n - 1;
                        continue;
                    }
                }
#endif
                if (line == trigger || line == (int)SR_PPU_NATIVE_HEIGHT ||
                    (active_hdma != NULL &&
                     sr_runner_event_enabled(SR_EVENT_MASK_REGISTER_ACCESS |
                                             SR_EVENT_MASK_MEMORY_WRITE)))
                    snes_setBeamPosition(snes, 0u, (uint16_t)line);
                g_sr_ppu_scanout_line(ppu, line);
#if SR_HDMA_HAS_MATRIX_PLAN
                if (active_hdma &&
#if SNESRECOMP_HDMA_MATRIX_SPANS
                    plan.remaining &&
#endif
                    scanout_matrix_line(snes, active_hdma, &plan)) {
                    if (plan.remaining &&
                        (line == trigger || line == (int)SR_PPU_NATIVE_HEIGHT))
                        scanout_matrix_finish(active_hdma, &plan);
                } else
#endif
                {
                    scanout_active_hdma_line(snes, &active_hdma);
                }
                if (line == trigger) trigger = scanout_visible_irq(snes, request, line, &armed, hdma, &active_hdma);
            }
            break;
        }
#endif
    }
#if SNESRECOMP_HDMA_CLOCKS
    scanout_clock_finish(hdma);
#endif
    for (line = 1; line <= ppu->extraBottomCur; ++line) {
        ppu_runMarginLine(ppu, (int)SR_PPU_NATIVE_HEIGHT + line);
        if (view_ready)
            view_ready = PpuRenderBackgroundViewLine(
                ppu, view, (int)SR_PPU_NATIVE_HEIGHT + line - 1);
    }
    for (unsigned i = 0; guards_ready && i < guard_count; ++i)
        if (guards[i].screen_y0 >= 0)
            guards_ready = PpuRenderBackgroundGuardBands(ppu, &guards[i],
                guard_bands ? request->background_guard_bands[i] : NULL);
    if (!guards_ready) for (unsigned i = 0; i < guard_count; ++i)
        PpuClearBackgroundGuard(&guards[i],
            guard_bands ? request->background_guard_bands[i] : NULL);
    const bool terrain_ready = request->struct_size >= SR_PPU_SCANOUT_REQUEST_WORLD_TERRAIN_SIZE &&
        request->world_terrain &&
        PpuRenderBackgroundGuardBands(ppu, request->world_terrain, request->world_terrain_bands);
    if (!terrain_ready && request->struct_size >= SR_PPU_SCANOUT_REQUEST_WORLD_TERRAIN_SIZE &&
        request->world_terrain)
        PpuClearBackgroundGuard(request->world_terrain, request->world_terrain_bands);
    if (native_view)
        view_ready = PpuRenderNativeBackgroundView(ppu, view);
    if (!view_ready && ppu->backgroundPacket) {
        ppu->backgroundPacket->words[2] &= ~4u;
        ppu->backgroundPacket->owned_sources &= ~4u;
    }
    snes_beginVblank(snes);
    if (request->flags & SR_PPU_SCANOUT_VBLANK_IRQ) {
        /* A V timer can acknowledge work during blanking. Keep the same
         * one-based callback line as visible scanout. Never advance the
         * beam into the following frame or fire one timer twice. */
        const int blank = snes->vPos;
        while (trigger >= blank && trigger <= SNES_FRAME_SCANLINES) {
            const int current = trigger;
            const uint16_t beam = current == SNES_FRAME_SCANLINES
                ? SNES_FRAME_SCANLINES - 1 : (uint16_t)current;
            snes_setBeamPosition(snes, 0u, beam);
            trigger = scanout_irq(snes, request, current);
            if (trigger <= current) break;
        }
    }

    out_result->final_state.struct_size = sizeof(out_result->final_state);
    (void)api->query_ppu_state(
        sr_runner_handle(snes), &out_result->final_state);
    out_result->flags =
        (view_ready ? SR_PPU_SCANOUT_BACKGROUND_VIEW_READY : 0u) |
        (guards_ready ? SR_PPU_SCANOUT_BACKGROUND_GUARDS_READY : 0u) |
        (terrain_ready ? SR_PPU_SCANOUT_WORLD_TERRAIN_READY : 0u) |
        (PpuAuthenticSurfaceReady(ppu)
            ? SR_PPU_SCANOUT_AUTHENTIC_SURFACE_READY : 0u) |
        (PpuAuthenticCameraFrameReady(
             ppu, kPpuAuthenticCameraLayer_Bg1)
            ? SR_PPU_SCANOUT_AUTHENTIC_CAMERA_BG1 : 0u) |
        (PpuAuthenticCameraFrameReady(
             ppu, kPpuAuthenticCameraLayer_Bg2)
            ? SR_PPU_SCANOUT_AUTHENTIC_CAMERA_BG2 : 0u);
    if (sr_runner_event_enabled(SR_EVENT_MASK_FRAME)) {
        sr_runner_emit_frame_boundary(
            snes,
            SR_EVENT_FRAME_END | SR_EVENT_FRAME_VBLANK |
                SR_EVENT_FRAME_SCANOUT,
            "scanout-end");
    }
    if ((request->flags &
         SR_PPU_SCANOUT_CAPTURE_PRESENTATION_DIGEST) != 0u)
        (void)capture_presentation_digest(snes, out_result);
    if (ppu->backgroundPacket) ppu->backgroundPacket->request_flags = packet_flags;
    ppu->backgroundPacket = NULL;
    ppu->objOverlayClearBindingGeneration = 0;
    return SR_RESULT_OK;
}

static SrResult rasterize_obj_range(
        Snes *snes, const SrPpuObjRasterRequest *request,
        SrPpuObjRasterResult *out_result) {
    PpuObjPart parts[128];
    PpuObjRangeBounds bounds;
    uint64_t row_bytes;
    uint64_t required_bytes;
    int part_count = 0;
    int width;
    int height;
    if (request->flags != 0u ||
        request->pixel_format != SR_PPU_OBJ_PIXEL_FORMAT_ARGB8888_U32)
        return SR_RESULT_UNSUPPORTED;
    if (snes->ppu == NULL) return SR_RESULT_UNAVAILABLE;
    if (request->first_sprite >= 128u || request->sprite_count == 0u ||
        request->sprite_count > 128u - request->first_sprite ||
        request->priority >= 4u || request->pixels == NULL)
        return SR_RESULT_INVALID_ARGUMENT;
    if (!PpuResolveObjSlots(
            snes->ppu, (uint8_t)request->first_sprite,
            (uint8_t)request->sprite_count, (uint8_t)request->priority,
            parts, 128, &part_count) ||
        !PpuGetPartBounds(parts, part_count, &bounds))
        return SR_RESULT_UNAVAILABLE;
    width = bounds.x1 - bounds.x0;
    height = bounds.y1 - bounds.y0;
    if (width <= 0 || height <= 0) return SR_RESULT_UNAVAILABLE;
    row_bytes = (uint64_t)(unsigned)width * sizeof(uint32_t);
    if (request->pitch_bytes < row_bytes ||
        request->pitch_bytes > (uint64_t)SIZE_MAX ||
        (request->pitch_bytes % sizeof(uint32_t)) != 0u ||
        ((uintptr_t)request->pixels % _Alignof(uint32_t)) != 0u)
        return SR_RESULT_INVALID_ARGUMENT;
    if ((uint64_t)(unsigned)(height - 1) >
        (UINT64_MAX - row_bytes) / request->pitch_bytes)
        return SR_RESULT_INVALID_ARGUMENT;
    required_bytes = (uint64_t)(unsigned)(height - 1) *
        request->pitch_bytes + row_bytes;
    if (request->pixel_byte_size < required_bytes)
        return SR_RESULT_INVALID_ARGUMENT;
    if (!PpuRasterizeParts(snes->ppu, parts, part_count, &bounds,
                           request->pixels, width, height,
                           (size_t)request->pitch_bytes))
        return SR_RESULT_UNAVAILABLE;
    out_result->x0 = bounds.x0;
    out_result->y0 = bounds.y0;
    out_result->x1 = bounds.x1;
    out_result->y1 = bounds.y1;
    out_result->width = (uint32_t)width;
    out_result->height = (uint32_t)height;
    return SR_RESULT_OK;
}

static SrResult resolve_obj_range(
        Snes *snes, const SrPpuObjResolveRequest *request,
        SrPpuObjResolveResult *out_result) {
    PpuObjRangeBounds bounds;
    int part_count = 0;
    if (request->flags != 0u || snes->ppu == NULL)
        return request->flags != 0u
            ? SR_RESULT_UNSUPPORTED : SR_RESULT_UNAVAILABLE;
    if (request->first_sprite >= 128u || request->sprite_count == 0u ||
        request->sprite_count > 128u - request->first_sprite ||
        request->priority >= 4u || request->parts == NULL ||
        request->part_capacity < request->sprite_count ||
        request->part_capacity > 128u ||
        ((uintptr_t)request->parts % _Alignof(SrPpuObjPart)) != 0u)
        return SR_RESULT_INVALID_ARGUMENT;
    if (!PpuResolveObjSlots(
            snes->ppu, (uint8_t)request->first_sprite,
            (uint8_t)request->sprite_count, (uint8_t)request->priority,
            request->parts, (int)request->part_capacity, &part_count))
        return SR_RESULT_UNAVAILABLE;
    out_result->part_count = (uint32_t)part_count;
    if (part_count == 0) return SR_RESULT_OK;
    if (!PpuGetPartBounds(request->parts, part_count, &bounds))
        return SR_RESULT_UNAVAILABLE;
    out_result->x0 = bounds.x0;
    out_result->y0 = bounds.y0;
    out_result->x1 = bounds.x1;
    out_result->y1 = bounds.y1;
    return SR_RESULT_OK;
}

static SrResult rasterize_obj_parts(
        Snes *snes, const SrPpuObjPartsRasterRequest *request,
        SrPpuObjRasterResult *out_result) {
    PpuObjRangeBounds bounds;
    uint64_t row_bytes;
    uint64_t required_bytes;
    int width;
    int height;
    if (request->flags != 0u || request->reserved != 0u ||
        request->pixel_format != SR_PPU_OBJ_PIXEL_FORMAT_ARGB8888_U32)
        return SR_RESULT_UNSUPPORTED;
    if (snes->ppu == NULL) return SR_RESULT_UNAVAILABLE;
    if (request->parts == NULL || request->part_count == 0u ||
        request->part_count > 128u || request->pixels == NULL ||
        ((uintptr_t)request->parts % _Alignof(SrPpuObjPart)) != 0u ||
        ((uintptr_t)request->pixels % _Alignof(uint32_t)) != 0u ||
        request->x0 < INT16_MIN || request->x0 > INT16_MAX ||
        request->y0 < INT16_MIN || request->y0 > INT16_MAX ||
        request->x1 < INT16_MIN || request->x1 > INT16_MAX ||
        request->y1 < INT16_MIN || request->y1 > INT16_MAX ||
        request->x1 <= request->x0 || request->y1 <= request->y0)
        return SR_RESULT_INVALID_ARGUMENT;
    for (uint64_t index = 0u; index < request->part_count; ++index) {
        const SrPpuObjPart *part = &request->parts[index];
        if (part->reserved != 0u || part->size == 0u || part->size > 64u ||
            (part->size & 7u) != 0u)
            return SR_RESULT_INVALID_ARGUMENT;
    }
    width = request->x1 - request->x0;
    height = request->y1 - request->y0;
    row_bytes = (uint64_t)(unsigned)width * sizeof(uint32_t);
    if (request->pitch_bytes < row_bytes ||
        request->pitch_bytes > (uint64_t)SIZE_MAX ||
        (request->pitch_bytes % sizeof(uint32_t)) != 0u ||
        (uint64_t)(unsigned)(height - 1) >
            (UINT64_MAX - row_bytes) / request->pitch_bytes)
        return SR_RESULT_INVALID_ARGUMENT;
    required_bytes = (uint64_t)(unsigned)(height - 1) *
        request->pitch_bytes + row_bytes;
    if (request->pixel_byte_size < required_bytes)
        return SR_RESULT_INVALID_ARGUMENT;
    bounds.x0 = (int16_t)request->x0;
    bounds.y0 = (int16_t)request->y0;
    bounds.x1 = (int16_t)request->x1;
    bounds.y1 = (int16_t)request->y1;
    if (!PpuRasterizeParts(
            snes->ppu, request->parts, (int)request->part_count, &bounds,
            request->pixels, width, height, (size_t)request->pitch_bytes))
        return SR_RESULT_UNAVAILABLE;
    out_result->x0 = request->x0;
    out_result->y0 = request->y0;
    out_result->x1 = request->x1;
    out_result->y1 = request->y1;
    out_result->width = (uint32_t)width;
    out_result->height = (uint32_t)height;
    return SR_RESULT_OK;
}

void sr_runner_bind_ppu_services(Snes *snes, bool enabled) {
    sr_runner_set_ppu_obj_raster_provider(
        snes, enabled ? rasterize_obj_range : NULL);
    sr_runner_set_ppu_obj_resolve_provider(
        snes, enabled ? resolve_obj_range : NULL);
    sr_runner_set_ppu_obj_parts_raster_provider(
        snes, enabled ? rasterize_obj_parts : NULL);
    sr_runner_set_ppu_scanout_provider(
        snes, enabled ? run_ppu_scanout : NULL);
}
