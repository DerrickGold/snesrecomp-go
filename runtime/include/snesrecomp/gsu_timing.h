#ifndef SNESRECOMP_GSU_TIMING_H
#define SNESRECOMP_GSU_TIMING_H
#include <stdint.h>
#include <stdbool.h>

/* Experimental NTSC line budget for reference comparisons. The rates
 * approximate Snes9x at 100% Super FX frequency. They do not model the
 * instruction pipeline or predict physical cart latency. All times below
 * are SNES master clocks, never host wall time. */
enum {
    SR_GSU_LINES = 262, SR_GSU_LINE_CLOCKS = 1364,
    SR_GSU_PERIOD = SR_GSU_LINES * SR_GSU_LINE_CLOCKS,
    SR_GSU_REFRESH = 40
};

typedef struct {
    uint32_t unavailable[SR_GSU_LINES + 1];
    uint32_t cpu, dma, concurrent, carry, serialized;
    uint32_t start, charged, issued, overlap_start, last_line;
    uint32_t first, ceiling;
    uint32_t defer_for, defer_pace;
    bool running, launch;
} SrGsuTiming;

static inline void sr_gsu_calendar(SrGsuTiming *t, unsigned line,
                                   const uint16_t *hdma, unsigned length) {
    t->defer_for = 0;
    t->unavailable[0] = 0;
    line %= SR_GSU_LINES;
    for (unsigned i = 0; i < SR_GSU_LINES; ++i) {
        unsigned stolen = line < length ? hdma[line] : 0;
        t->unavailable[i + 1] = t->unavailable[i] + SR_GSU_REFRESH + stolen;
        if (++line == SR_GSU_LINES) line = 0;
    }
}

/* Exact in the measured NTSC range, including a full period of carry.
 * Let x=3*clock, k=floor(x/4096), d=floor(x/4092). Here k<=d<=k+1
 * because d<1024. Adding 4*(k+1) crosses the next 4096 boundary iff
 * x >= (k+1)*4092. The upper bound excludes overflow. */
static inline unsigned sr_gsu_line(unsigned clock) {
    if (clock >= 1024u * SR_GSU_LINE_CLOCKS) return clock / SR_GSU_LINE_CLOCKS;
    unsigned x = clock * 3u;
    return (x + 4u * ((x >> 12) + 1u)) >> 12;
}

static inline uint32_t sr_gsu_unavailable(const SrGsuTiming *t, uint32_t clock) {
    if (clock >= SR_GSU_PERIOD) return t->unavailable[SR_GSU_LINES];
    return t->unavailable[sr_gsu_line(clock + SR_GSU_LINE_CLOCKS / 2)];
}

static inline uint32_t sr_gsu_available(const SrGsuTiming *t, uint32_t clock) {
    uint32_t lost = sr_gsu_unavailable(t, clock);
    return lost < clock ? clock - lost : 0;
}

/* Group refresh and HDMA at each line midpoint as in the diagnostic.
 * From below, each non-final inverse step advances to a later line
 * with a larger prefix. No fixed five-step limit on heavy DMA. */
static inline uint32_t sr_gsu_master(const SrGsuTiming *t, uint32_t cpu) {
    if (cpu >= sr_gsu_available(t, SR_GSU_PERIOD))
        return cpu + t->unavailable[SR_GSU_LINES];
    uint32_t now = cpu;
    for (unsigned i = 0; i <= SR_GSU_LINES; ++i) {
        uint32_t next = cpu + sr_gsu_unavailable(t, now);
        if (next == now) break;
        now = next;
    }
    return now;
}

static inline uint32_t sr_gsu_elapsed(const SrGsuTiming *t) {
    return t->cpu + t->dma + t->serialized + t->carry;
}

static inline bool sr_gsu_period_due_at(const SrGsuTiming *t, uint32_t elapsed) {
    return t->issued && elapsed >= sr_gsu_available(t, SR_GSU_PERIOD);
}

static inline bool sr_gsu_period_due(const SrGsuTiming *t) {
    return sr_gsu_period_due_at(t, sr_gsu_elapsed(t));
}

/* Temporarily retain the diagnostic's partial overrun policy for
 * synchronous polls. Multi-period overruns do not establish phase. */
static inline void sr_gsu_next_period(SrGsuTiming *t, bool vertical_timer) {
    unsigned now = sr_gsu_master(t, sr_gsu_elapsed(t));
    t->carry = vertical_timer && t->issued && now > SR_GSU_PERIOD &&
               now < 2 * SR_GSU_PERIOD ? now - SR_GSU_PERIOD : 0;
    t->cpu = t->dma = t->serialized = t->concurrent = t->issued = 0;
    t->overlap_start = t->charged = t->start = 0;
    t->last_line = UINT32_MAX;
    t->launch = false;
    t->first = 0;
    t->ceiling = SR_GSU_LINES;
    t->defer_for = 0;
}

/* A launch may consume the current line once. A continuation across a
 * raster boundary starts at line zero without another launch grant. */
static inline void sr_gsu_begin_run(SrGsuTiming *t) {
    if (t->running) return;
    t->running = true;
    t->overlap_start = t->concurrent;
    t->charged = 0;
    t->start = sr_gsu_master(t, sr_gsu_elapsed(t));
    unsigned line = sr_gsu_line(t->start);
    t->launch = line != t->last_line;
    if (!t->launch) ++line;
    t->first = line;
    t->ceiling = line < SR_GSU_LINES ? SR_GSU_LINES - line : 0;
}

static inline unsigned sr_gsu_overlap_end(const SrGsuTiming *t) {
    return sr_gsu_master(t, sr_gsu_available(t, t->start) +
                         (t->concurrent - t->overlap_start));
}

static inline unsigned sr_gsu_line_budget(const SrGsuTiming *t, unsigned pace,
                                          unsigned until, unsigned poll_budget) {
    unsigned limit = t->ceiling * pace;
    unsigned budget = poll_budget;
    if (!budget) {
        if (t->charged >= limit) return 0;
        unsigned first = t->first;
        unsigned line = sr_gsu_line(until);
        unsigned rows = line > first ? line - first : t->launch;
        unsigned credit = rows * pace;
        budget = credit > t->charged ? credit - t->charged : 0;
    }
    if (limit > t->charged && budget > limit - t->charged) budget = limit - t->charged;
    return budget;
}

/* A nonpolling CPU block cannot produce a new grant until the next
 * eligible line. The inverse below starts from zero stolen clocks.
 * Before available(target) it cannot reach target since all prefixes
 * up to target are bounded by the prefix at target. Check the period
 * deadline separately in case the final HDMA transfer is unusually long.
 * A rate change, calendar change or synchronous wait needs a fresh check. */
static inline bool sr_gsu_deferred_at(const SrGsuTiming *t, unsigned pace,
                                       uint32_t concurrent) {
    return t->running && t->defer_pace == pace &&
           concurrent - t->overlap_start < t->defer_for;
}

static inline bool sr_gsu_deferred(const SrGsuTiming *t, unsigned pace) {
    return sr_gsu_deferred_at(t, pace, t->concurrent);
}

/* Retire a CPU span only if no scheduler work becomes due. Pace is
 * zero for CPU-only time, otherwise the current coprocessor rate. The
 * caller must exclude launches, stops, polls and pending interrupts.
 * Failure leaves the charge for the complete checkpoint to apply once. */
static inline bool sr_gsu_try_retire(SrGsuTiming *t, uint32_t clocks, unsigned pace) {
    if (pace) {
        uint32_t next = t->concurrent + clocks;
        if (!sr_gsu_deferred_at(t, pace, next)) return false;
        t->concurrent = next;
    } else {
        if (sr_gsu_period_due_at(t, sr_gsu_elapsed(t) + clocks)) return false;
        t->cpu += clocks;
    }
    return true;
}

/* Keep a snapshot only across uninterrupted CPU spans. Refresh after
 * changes to DMA, serialized time, carry, issued work, the calendar, or
 * any run/defer state. The caller still excludes pending interrupts and
 * polls. A zero limit (including a cleared snapshot) always declines. */
typedef struct {
    uint32_t bias, limit, pace;
} SrGsuDeadline;

static inline SrGsuDeadline sr_gsu_deadline(const SrGsuTiming *t, unsigned pace) {
    SrGsuDeadline d;
    d.pace = pace;
    if (pace) {
        d.bias = 0u - t->overlap_start;
        d.limit = t->running && t->defer_pace == pace ? t->defer_for : 0;
    } else {
        d.bias = t->dma + t->serialized + t->carry;
        /* With no issued work, defer the single UINT32_MAX case to
         * the full checkpoint rather than reserving another flag. */
        d.limit = t->issued ? sr_gsu_available(t, SR_GSU_PERIOD) : UINT32_MAX;
    }
    return d;
}

static inline bool sr_gsu_try_deadline(SrGsuTiming *t, const SrGsuDeadline *d,
                                       uint32_t clocks, unsigned pace) {
    if (d->pace != pace) return false;
    uint32_t *counter = pace ? &t->concurrent : &t->cpu;
    uint32_t next = *counter + clocks;
    uint32_t elapsed = next + d->bias;
    if (elapsed >= d->limit) return false;
    *counter = next;
    return true;
}

/* Admit at least two loop heads or leave the ordinary path untouched.
 * Initial includes pending work up to the first head. Each subsequent
 * head costs a full lap. The final head itself remains pending. Unlike a
 * single checkpoint, the biased elapsed time may not wrap past a grant. */
static inline uint32_t sr_gsu_try_repeats(SrGsuTiming *t, const SrGsuDeadline *d,
                                          unsigned pace, uint32_t initial,
                                          uint32_t repeat, uint32_t requested) {
    if (requested < 2 || !repeat || d->pace != pace) return 0;
    uint32_t *counter = pace ? &t->concurrent : &t->cpu;
    uint32_t elapsed = *counter + d->bias;
    if (elapsed >= d->limit) return 0;
    uint32_t room = d->limit - elapsed - 1u;
    if (initial > room || repeat > room - initial) return 0;
    room -= initial;
    uint32_t laps = requested - 1u;
    /* Divide only for a partial batch. The resulting charge, including
     * initial, fits in 32 bits. The raw counter can wrap independently. */
    if ((uint64_t)laps * repeat > room) laps = room / repeat;
    *counter += initial + laps * repeat;
    return laps + 1u;
}

/* Put off the next grant of an unfinished run. With nothing ahead it waits
 * for the line after those already charged. An adapter that knows that the
 * run still needs `ahead` more units, and that nothing can observe it before
 * it ends, can wait for the line that grants them all. The run then ends on
 * the same line as with a grant per line. Call after sr_gsu_retire_run.
 * Before a poll, rate or calendar change, or sr_gsu_next_period, settle
 * earned work with sr_gsu_credit() at the old pace. Otherwise a poll can
 * miss a completion, or a new period can discard the lines already earned. */
static inline void sr_gsu_defer(SrGsuTiming *t, unsigned pace, unsigned ahead) {
    t->defer_for = 0;
    if (!pace || pace > UINT32_MAX / SR_GSU_LINES) return;
    unsigned limit = t->ceiling * pace;
    if (t->charged >= limit || (t->launch && t->charged < pace)) return;
    /* Clamp before adding: the remaining job can span many periods. */
    unsigned rows = t->ceiling;
    if (ahead < limit - t->charged) {
        unsigned last = t->charged + (ahead ? ahead - 1u : 0u);
        rows = last / pace + 1u;
    }
    uint32_t stop = sr_gsu_available(t, (t->first + rows) * SR_GSU_LINE_CLOCKS);
    uint32_t wrap = sr_gsu_available(t, SR_GSU_PERIOD);
    uint32_t start = sr_gsu_available(t, t->start);
    if (stop > wrap) stop = wrap;
    if (stop > start) {
        t->defer_for = stop - start;
        t->defer_pace = pace;
    }
}

/* Query only. Issue up to this many units, then pass the actual count
 * and completion status to sr_gsu_retire_run before changing the clock.
 * A grant at the period boundary belongs to the next period. */
static inline unsigned sr_gsu_credit(const SrGsuTiming *t, unsigned pace) {
    if (!t->running || !pace || pace > UINT32_MAX / SR_GSU_LINES) return 0;
    unsigned until = sr_gsu_overlap_end(t);
    if (until >= SR_GSU_PERIOD) until = SR_GSU_PERIOD - 1u;
    return sr_gsu_line_budget(t, pace, until, 0);
}

static inline void sr_gsu_retire_run(SrGsuTiming *t, unsigned pace, unsigned issued,
                                     bool done, bool polling, unsigned until) {
    t->charged += issued;
    t->issued += issued;
    t->defer_for = 0;
    if (!done) {
        if (!polling) sr_gsu_defer(t, pace, 0);
        return;
    }
    if (!t->charged) {
        t->running = false;
        return;
    }
    unsigned rows = (t->charged + pace - 1) / pace;
    bool immediate = t->launch && rows == 1;
    unsigned first = t->first;
    t->last_line = immediate ? first : UINT32_MAX;
    unsigned end = immediate ? t->start : (first + rows) * SR_GSU_LINE_CLOCKS;
    if (!polling && end < until) end = until;
    t->serialized += sr_gsu_available(t, end) - sr_gsu_available(t, t->start);
    t->running = false;
}
#endif
