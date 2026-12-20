/**
 * @file hot_blocks.h
 * @brief Host-only execution counts for v2regen hot-blocks.
 *
 * Use one collector per run, on one thread. Count either runner block
 * events or calls to the port's block checkpoint. The collector owns no
 * runtime state and installs no observers. See docs/HOT_BLOCKS.md.
 */
#pragma once

#include <inttypes.h>
#include <stdbool.h>
#include <stdio.h>
#include <stdlib.h>
#include "snesrecomp/runner/events.h"

#ifdef __cplusplus
extern "C" {
#endif

typedef struct SrHotBlockCount {
    uint64_t window, current, peak, total;
} SrHotBlockCount;

/* Use the entire guest PC, including low-bank offsets and RAM. A page of
 * 1,024 counters is allocated only on the first hit in that region. */
enum { kSrHotPage = 1024, kSrHotPages = 0x1000000 / kSrHotPage };
typedef struct SrHotBlocks {
    uint64_t tick, window;
    uint32_t span;
    bool failed;
    SrHotBlockCount *pages[kSrHotPages];
} SrHotBlocks;

/** Windows are fixed, non-overlapping groups of span guest ticks from tick 0. */
static inline SrHotBlocks *sr_hot_blocks_create(uint32_t span) {
    if (!span) return NULL;
    SrHotBlocks *h = (SrHotBlocks *)calloc(1, sizeof(*h));
    if (h) h->span = span;
    return h;
}

static inline void sr_hot_blocks_destroy(SrHotBlocks *h) {
    if (!h) return;
    for (unsigned i = 0; i < kSrHotPages; ++i) free(h->pages[i]);
    free(h);
}

/** The high byte of a clock token is metadata. Record at entry, before
 * invoking a scheduler that might run nested guest code. A failed run is
 * never exported, even if the observer cannot return an error. */
static inline void sr_hot_blocks_count(SrHotBlocks *h, uint64_t tick, uint32_t token) {
    if (!h || h->failed) return;
    if (h->tick != tick) {
        if (tick < h->tick) {
            h->failed = true;
            return;
        }
        h->tick = tick;
        h->window = tick / h->span;
    }
    uint32_t pc = token & 0xffffffu;
    SrHotBlockCount **page = &h->pages[pc / kSrHotPage];
    if (!*page) {
        *page = (SrHotBlockCount *)calloc(kSrHotPage, sizeof(**page));
        if (!*page) {
            h->failed = true;
            return;
        }
    }
    SrHotBlockCount *c = &(*page)[pc % kSrHotPage];
    if (c->window != h->window) {
        c->window = h->window;
        c->current = 0;
    }
    if (c->total == UINT64_MAX) {
        h->failed = true;
        return;
    }
    ++c->total;
    if (++c->current > c->peak) c->peak = c->current;
}

/** Callback for an SR_EVENT_MASK_EXECUTION_BLOCK subscription. */
static inline void sr_hot_blocks_observe(void *data, SrRunnerHandle *runner,
                                          const SrRunnerEvent *event) {
    (void)runner;
    if (event->type == SR_EVENT_EXECUTION_BLOCK)
        sr_hot_blocks_count((SrHotBlocks *)data, event->frame_counter, event->pc24);
}

/** Write PC, peak hits / ticks per window, and total hits in PC order.
 * Include the last partial window at full denominator. No floating-point
 * conversion or locale dependency. Check fclose as well for buffered errors. */
static inline bool sr_hot_blocks_write(const SrHotBlocks *h, FILE *out) {
    if (!h || h->failed || !out) return false;
    bool any = false;
    for (unsigned i = 0; i < kSrHotPages; ++i) {
        if (!h->pages[i]) continue;
        for (unsigned j = 0; j < kSrHotPage; ++j) {
            const SrHotBlockCount *c = &h->pages[i][j];
            if (!c->total) continue;
            if (fprintf(out, "%06x %" PRIu64 "/%" PRIu32 " %" PRIu64 "\n",
                        i * kSrHotPage + j, c->peak, h->span, c->total) < 0)
                return false;
            any = true;
        }
    }
    return any && !ferror(out);
}

#ifdef __cplusplus
}
#endif
