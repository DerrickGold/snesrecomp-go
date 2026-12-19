/* Synthetic NTSC scheduler tests. No cartridge or host timer is needed. */
#include "snesrecomp/gsu_timing.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#define CHECK(x) do { if (!(x)) { \
    fprintf(stderr, "GSU timing, line %d: %s\n", __LINE__, #x); exit(1); \
} } while (0)

enum { line = 1364, lines = 262, period = lines * line, usable = line - 40, poll = 16384 };

static SrGsuTiming fresh(void) {
    SrGsuTiming t = {.last_line = UINT32_MAX};
    sr_gsu_calendar(&t, 0, NULL, 0);
    return t;
}

/* Check the accumulated calendar independently, then find each first
 * reachable master clock by walking forward one clock at a time. This
 * also exercises the discontinuities where a midpoint steal is charged. */
static void check_calendar(unsigned raster, const uint16_t *hdma, unsigned length) {
    SrGsuTiming t = {.unavailable = {1234}};
    sr_gsu_calendar(&t, raster, hdma, length);
    unsigned stolen = 0;
    CHECK(sr_gsu_unavailable(&t, 0) == 0);
    for (unsigned i = 0; i < lines; ++i) {
        const unsigned row = (raster + i) % lines;
        const unsigned midpoint = i * line + line / 2;
        CHECK(sr_gsu_unavailable(&t, midpoint - 1) == stolen);
        stolen += 40 + (row < length ? hdma[row] : 0);
        CHECK(sr_gsu_unavailable(&t, midpoint) == stolen);
        CHECK(sr_gsu_available(&t, midpoint) <= midpoint); /* no underflow */
        CHECK(sr_gsu_available(&t, (i+1) * line) == (i+1) * line - stolen);
    }
    const unsigned full = period - stolen;
    CHECK(sr_gsu_available(&t, period) == full);
    CHECK(sr_gsu_unavailable(&t, period + 1) == stolen);
    unsigned master = 0;
    for (unsigned cpu = 0; cpu < full; ++cpu) {
        while (master < period && sr_gsu_available(&t, master) < cpu) ++master;
        if (sr_gsu_master(&t, cpu) != master) {
            fprintf(stderr, "raster %u, CPU %u, expected master %u, got %u\n",
                    raster, cpu, master, sr_gsu_master(&t, cpu));
            exit(1);
        }
    }
    CHECK(sr_gsu_master(&t, full) == period);
    CHECK(sr_gsu_master(&t, full + 13) == period + 13);
    t.issued = 1;
    t.cpu = full - 1;
    CHECK(!sr_gsu_period_due(&t));
    ++t.cpu;
    CHECK(sr_gsu_period_due(&t));
    t.dma = 13;
    sr_gsu_next_period(&t, true);
    CHECK(t.carry == 13);
}

static void check_launch(unsigned pace) {
    SrGsuTiming t = fresh();
    t.cpu = 32;
    t.dma = 45;
    t.concurrent = 4000;
    sr_gsu_begin_run(&t);
    CHECK(t.start == 77 && t.launch && t.first == 0 && t.ceiling == lines);
    CHECK(sr_gsu_overlap_end(&t) == 77);
    CHECK(sr_gsu_line_budget(&t, pace, 77, 0) == pace);
    /* A blocked device consumes no credit. Re-entry and partial issue
     * must not grant a second burst on this line. */
    sr_gsu_retire_run(&t, pace, 0, false, false, 77);
    CHECK(t.running && !t.issued && !t.charged && !t.serialized);
    sr_gsu_retire_run(&t, pace, 11, false, false, 77);
    t.concurrent += usable - 77;
    sr_gsu_begin_run(&t);
    CHECK(sr_gsu_overlap_end(&t) == line);
    CHECK(sr_gsu_line_budget(&t, pace, line, 0) == pace - 11);
    sr_gsu_retire_run(&t, pace, pace - 11, false, false, line);
    CHECK(sr_gsu_line_budget(&t, pace, 2*line - 1, 0) == 0);
    t.concurrent += usable;
    const unsigned until = sr_gsu_overlap_end(&t);
    CHECK(until == 2*line && sr_gsu_line_budget(&t, pace, until, 0) == pace);
    sr_gsu_retire_run(&t, pace, 1, true, false, until);
    CHECK(!t.running && t.issued == pace + 1 && t.serialized == 2*usable - 77);
    CHECK(sr_gsu_elapsed(&t) == 2*usable && t.last_line == UINT32_MAX);
}

static void check_same_line(unsigned pace) {
    SrGsuTiming t = fresh();
    t.cpu = 100;
    sr_gsu_begin_run(&t);
    CHECK(sr_gsu_line_budget(&t, pace, 100, poll) == poll);
    sr_gsu_retire_run(&t, pace, pace, true, true, 100);
    CHECK(!t.running && !t.serialized && t.last_line == 0);
    sr_gsu_begin_run(&t);
    CHECK(!t.launch && t.first == 1 && t.ceiling == lines - 1);
    CHECK(sr_gsu_line_budget(&t, pace, 100, 0) == 0);
    CHECK(sr_gsu_line_budget(&t, pace, line, 0) == 0);
    CHECK(sr_gsu_line_budget(&t, pace, 2*line, 0) == pace);
    /* A synchronous poll can request more work immediately. It still
     * pays for the row following the first launch, even for one op. */
    CHECK(sr_gsu_line_budget(&t, pace, 100, poll) == poll);
    sr_gsu_retire_run(&t, pace, 1, true, true, 100);
    CHECK(sr_gsu_elapsed(&t) == 2*usable);
    sr_gsu_begin_run(&t);
    CHECK(t.launch && t.start == 2*line && t.first == 2);
    t.concurrent += 58;
    sr_gsu_retire_run(&t, pace, 1, true, false, sr_gsu_overlap_end(&t));
    CHECK(sr_gsu_elapsed(&t) == 2*usable + 58);
}

static void check_boundary(unsigned pace) {
    SrGsuTiming t = fresh();
    t.cpu = (lines - 1) * usable + 100;
    sr_gsu_begin_run(&t);
    CHECK(t.ceiling == 1 && t.first == lines - 1 && t.launch);
    CHECK(sr_gsu_line_budget(&t, pace, t.start, poll) == pace);
    sr_gsu_retire_run(&t, pace, pace - 1, false, true, t.start);
    CHECK(sr_gsu_line_budget(&t, pace, t.start, poll) == 1);
    sr_gsu_retire_run(&t, pace, 1, false, true, t.start);
    CHECK(sr_gsu_line_budget(&t, pace, period + line, 0) == 0);
    /* A synchronous poll may overrun after using its final row. Carry
     * the excess once, without charging the previous period twice. */
    SrGsuTiming sync = t;
    CHECK(sr_gsu_line_budget(&sync, pace, sync.start, poll) == poll);
    sr_gsu_retire_run(&sync, pace, 1, true, true, sync.start);
    CHECK(sr_gsu_period_due(&sync));
    sr_gsu_next_period(&sync, true);
    CHECK(!sync.running && sync.carry == line && sr_gsu_elapsed(&sync) == line);
    sr_gsu_next_period(&sync, true);
    CHECK(!sync.carry);
    /* A granted run that crosses the raster can instead resume. It has
     * no second launch grant and no overlapping work from the old period. */
    sr_gsu_next_period(&t, true);
    CHECK(t.running && !t.issued && !t.charged && !t.concurrent && !t.carry);
    sr_gsu_begin_run(&t);
    CHECK(!t.launch && !t.first && !t.start && t.ceiling == lines);
    CHECK(sr_gsu_line_budget(&t, pace, line - 1, 0) == 0);
    CHECK(sr_gsu_line_budget(&t, pace, line, 0) == pace);
    sr_gsu_retire_run(&t, pace, 2, true, false, line);
    CHECK(!t.running && sr_gsu_elapsed(&t) == usable);
}

static void check_period(void) {
    SrGsuTiming t = fresh();
    t.cpu = lines * usable + 6;
    t.concurrent = period;
    CHECK(!sr_gsu_period_due(&t)); /* no GO work */
    sr_gsu_next_period(&t, true);
    CHECK(!t.running && !t.issued && !t.charged && !sr_gsu_elapsed(&t));
    CHECK(!t.concurrent && !t.overlap_start && t.last_line == UINT32_MAX);

    /* Ending an empty run mid-line cannot refund a negative duration. */
    t.cpu = 99;
    sr_gsu_begin_run(&t);
    sr_gsu_retire_run(&t, 370, 0, true, true, 99);
    CHECK(!t.running && !t.serialized && !t.issued && t.last_line == UINT32_MAX);

    const unsigned over[] = {0, 1, period - 1, period, period + 1};
    for (unsigned timer = 0; timer <= 1; ++timer)
    for (unsigned i = 0; i < sizeof over / sizeof over[0]; ++i) {
        t = fresh();
        t.issued = 1;
        t.cpu = lines * usable - 24;
        t.dma = 14;
        t.serialized = 10 + over[i];
        CHECK(sr_gsu_period_due(&t));
        sr_gsu_next_period(&t, timer != 0);
        CHECK(t.carry == (timer && over[i] < period ? over[i] : 0));
        CHECK(!t.cpu && !t.dma && !t.serialized && !t.issued);
    }
}

/* Compare every deferral against the full grant calculation, including
 * one-byte stalls, partial grants and the last visible HDMA line. */
static void check_defer(unsigned pace, const uint16_t *hdma) {
    SrGsuTiming t = fresh();
    sr_gsu_calendar(&t, 0, hdma, 225);
    t.cpu = 123;
    sr_gsu_begin_run(&t);
    unsigned skipped = 0;
    for (unsigned i=0; i<=period; i+=7) {
        t.concurrent = i;
        unsigned until = sr_gsu_overlap_end(&t);
        unsigned grant = sr_gsu_line_budget(&t, pace, until, 0);
        if (sr_gsu_deferred(&t, pace)) {
            CHECK(!grant && until < period && t.charged < t.ceiling * pace);
            CHECK(!sr_gsu_deferred(&t, pace + 1));
            ++skipped;
        } else if (until >= period) break;
        else sr_gsu_retire_run(&t, pace, grant > 1 ? grant - 1 : grant,
                               false, false, until);
    }
    CHECK(skipped > 20000);
    sr_gsu_next_period(&t, true);
    CHECK(!sr_gsu_deferred(&t, pace));
    sr_gsu_begin_run(&t);
    sr_gsu_retire_run(&t, pace, 0, false, false, 0);
    CHECK(sr_gsu_deferred(&t, pace));
    sr_gsu_calendar(&t, 0, NULL, 0);
    CHECK(!sr_gsu_deferred(&t, pace));
}

/* Granting a run in one piece must leave the clock where a grant per line
 * leaves it, whatever its length and however often the CPU looks. */
static void check_whole_run(unsigned pace, const uint16_t *hdma, unsigned step) {
    for (unsigned total = 1; total < 150u * pace; total += total / 3u + 1u) {
        SrGsuTiming t[2];
        unsigned grants[2] = {0};
        for (unsigned whole = 0; whole < 2; ++whole) {
            SrGsuTiming *const now = &t[whole];
            *now = fresh();
            sr_gsu_calendar(now, 207, hdma, hdma ? 225 : 0);
            now->cpu = 900;
            sr_gsu_begin_run(now);
            for (unsigned left = total; left; now->concurrent += step) {
                if (sr_gsu_deferred(now, pace)) continue;
                const unsigned until = sr_gsu_overlap_end(now);
                CHECK(until < period);
                unsigned n = sr_gsu_line_budget(now, pace, until, 0);
                if (n > left) n = left;
                left -= n;
                ++grants[whole];
                sr_gsu_retire_run(now, pace, n, !left, false, until);
                if (whole && left) sr_gsu_defer(now, pace, left);
            }
        }
        CHECK(!t[0].running && memcmp(&t[0], &t[1], sizeof t[0]) == 0);
        CHECK(grants[1] <= grants[0] && grants[1] <= 3);
    }
    /* A run that cannot end in this period waits for the period's end. */
    SrGsuTiming t = fresh();
    t.cpu = 900;
    sr_gsu_begin_run(&t);
    sr_gsu_retire_run(&t, pace, pace, false, false, t.start);
    sr_gsu_defer(&t, pace, 1000u * pace);
    CHECK(t.defer_for == sr_gsu_available(&t, period) - sr_gsu_available(&t, t.start));
    sr_gsu_defer(&t, pace, UINT32_MAX);
    CHECK(t.defer_for == sr_gsu_available(&t, period) - sr_gsu_available(&t, t.start));
    sr_gsu_defer(&t, 0, 1);
    CHECK(!t.defer_for && !sr_gsu_credit(&t, 0));
    sr_gsu_defer(&t, UINT32_MAX, 1);
    CHECK(!t.defer_for && !sr_gsu_credit(&t, UINT32_MAX));
}

/* A poll only grants 'poll' more units. A whole-run adapter must issue the
 * earlier lines first, while the pace that earned them is still in effect. */
static void check_interrupted_run(unsigned pace) {
    const unsigned total = poll + 2u * pace;
    SrGsuTiming plain = fresh(), whole;
    CHECK(!sr_gsu_credit(&plain, pace));
    sr_gsu_begin_run(&plain);
    sr_gsu_retire_run(&plain, pace, pace, false, false, plain.start);
    memcpy(&whole, &plain, sizeof whole);
    sr_gsu_defer(&whole, pace, total - pace);
    for (unsigned i = 1; i <= 9; ++i) {
        plain.concurrent = whole.concurrent = i * usable;
        CHECK(sr_gsu_deferred(&whole, pace));
        unsigned n = sr_gsu_line_budget(&plain, pace, i * line, 0);
        sr_gsu_retire_run(&plain, pace, n, false, false, i * line);
    }
    CHECK(total - plain.charged <= poll && total - whole.charged > poll);
    unsigned n = sr_gsu_credit(&whole, pace);
    CHECK(n == 8u * pace && n == sr_gsu_credit(&whole, pace));
    sr_gsu_retire_run(&whole, pace, n, false, false, sr_gsu_overlap_end(&whole));
    CHECK(!sr_gsu_credit(&whole, pace));
    CHECK(memcmp(&whole, &plain, sizeof whole) == 0);

    /* A rate change invalidates the deadline. The next line must see
     * exactly the same previously charged work as in the per-line run. */
    unsigned changed = pace == 370 ? 925 : 370;
    CHECK(!sr_gsu_deferred(&whole, changed));
    plain.concurrent = 10 * usable;
    unsigned expected = 10 * changed > 9 * pace ? 10 * changed - 9 * pace : 0;
    CHECK(sr_gsu_credit(&plain, changed) == expected);
    n = total - whole.charged;
    CHECK(n <= sr_gsu_line_budget(&whole, pace, 9 * line, poll));
    sr_gsu_retire_run(&whole, pace, n, true, true, 9 * line);
    CHECK(!whole.running && whole.issued == total && !sr_gsu_credit(&whole, pace));
}

static void check_period_credit(unsigned pace) {
    SrGsuTiming t = fresh();
    t.cpu = (lines - 5) * usable;
    sr_gsu_begin_run(&t);
    sr_gsu_retire_run(&t, pace, pace, false, false, t.start);
    sr_gsu_defer(&t, pace, 10 * pace);
    CHECK(t.defer_for == 5 * usable);
    /* Only grants strictly before the boundary belong to this period.
     * Crossing it in one CPU block cannot issue next-period work. */
    t.concurrent = t.defer_for - 1u;
    CHECK(sr_gsu_deferred(&t, pace) && sr_gsu_credit(&t, pace) == 3 * pace);
    t.concurrent += 1u + usable;
    CHECK(!sr_gsu_deferred(&t, pace) && sr_gsu_credit(&t, pace) == 3 * pace);
    sr_gsu_retire_run(&t, pace, sr_gsu_credit(&t, pace), false, true, 0);
    CHECK(t.issued == 4 * pace && !sr_gsu_credit(&t, pace));
    sr_gsu_next_period(&t, true);
    CHECK(t.running && !t.launch && !sr_gsu_credit(&t, pace));
    t.concurrent = usable;
    CHECK(sr_gsu_credit(&t, pace) == pace);
}

static void check_fused_retirement(unsigned pace) {
    SrGsuTiming t = fresh();
    t.carry = 34;
    t.dma = 121;
    t.serialized = 55;
    t.issued = 1;
    unsigned usable_cpu = usable * lines - t.carry - t.dma - t.serialized;
    CHECK(sr_gsu_try_retire(&t, usable_cpu - 1u, 0));
    CHECK(!sr_gsu_try_retire(&t, 1, 0) && !sr_gsu_try_retire(&t, 99, 0));
    CHECK(t.cpu == usable_cpu - 1u && !t.concurrent && !sr_gsu_period_due(&t));
    t.issued = 0;
    CHECK(sr_gsu_try_retire(&t, 1, 0) && t.cpu == usable_cpu);

    t = fresh();
    t.concurrent = 100;
    CHECK(!sr_gsu_try_retire(&t, 3, pace));
    sr_gsu_begin_run(&t);
    sr_gsu_retire_run(&t, pace, pace, false, false, 0);
    CHECK(t.defer_for > 1 && !sr_gsu_try_retire(&t, 1, pace + 1u));
    CHECK(sr_gsu_try_retire(&t, t.defer_for - 1u, pace));
    unsigned now = 100 + t.defer_for - 1u;
    CHECK(t.concurrent == now && !t.cpu && sr_gsu_deferred(&t, pace));
    CHECK(!sr_gsu_try_retire(&t, 1, pace) && !sr_gsu_try_retire(&t, 17, pace));
    CHECK(t.concurrent == now && !t.cpu);
    sr_gsu_calendar(&t, 0, NULL, 0);
    CHECK(!sr_gsu_try_retire(&t, 0, pace));
}

/* Probe either side of a biased deadline, a counter wrap, and the wrap
 * of the biased total. A failed attempt must preserve the entire state. */
static void probe_deadline(const SrGsuTiming *t, unsigned pace) {
    const SrGsuDeadline d = sr_gsu_deadline(t, pace);
    const uint32_t counter = pace ? t->concurrent : t->cpu;
    const uint32_t elapsed = pace ? counter - t->overlap_start : sr_gsu_elapsed(t);
    const uint32_t until = d.limit - elapsed;
    const uint32_t charges[] = {
        0, 1, UINT32_MAX, until - 1u, until, until + 1u,
        UINT32_MAX - counter, 0u - counter, UINT32_MAX - elapsed, 0u - elapsed
    };
    CHECK(d.pace == pace && (uint32_t)(counter + d.bias) == elapsed);
    for (unsigned i = 0; i < sizeof charges / sizeof charges[0]; ++i) {
        SrGsuTiming plain, cached;
        memcpy(&plain, t, sizeof plain);
        memcpy(&cached, t, sizeof cached);
        bool ok = sr_gsu_try_retire(&plain, charges[i], pace);
        bool fast = sr_gsu_try_deadline(&cached, &d, charges[i], pace);
        if (!fast) CHECK(memcmp(&cached, t, sizeof cached) == 0);
        if (!pace && !t->issued && sr_gsu_elapsed(&plain) == UINT32_MAX) {
            /* Conservative rejection must still charge exactly once on retry. */
            CHECK(ok && !fast && sr_gsu_try_retire(&cached, charges[i], pace));
        } else CHECK(fast == ok);
        CHECK(memcmp(&cached, &plain, sizeof cached) == 0);
    }
}

/* Reuse one snapshot across successive charges through the first refusal.
 * A cleared snapshot or a changed rate must decline even a small charge. */
static void reuse_deadline(const SrGsuTiming *t, unsigned pace) {
    const SrGsuDeadline d = sr_gsu_deadline(t, pace), invalid = {0};
    SrGsuTiming plain, cached;
    memcpy(&plain, t, sizeof plain);
    memcpy(&cached, t, sizeof cached);
    CHECK(!sr_gsu_try_deadline(&cached, &invalid, 1, pace));
    CHECK(!sr_gsu_try_deadline(&cached, &d, 1, pace + 1u));
    if (pace) CHECK(!sr_gsu_try_deadline(&cached, &d, 1, 0));
    CHECK(memcmp(&cached, t, sizeof cached) == 0);
    unsigned n = 0;
    while (sr_gsu_try_retire(&plain, 37, pace)) {
        CHECK(sr_gsu_try_deadline(&cached, &d, 37, pace));
        CHECK(++n <= period / 37);
    }
    CHECK(n > 1 && !sr_gsu_try_deadline(&cached, &d, 37, pace));
    CHECK(memcmp(&cached, &plain, sizeof cached) == 0);
}

static void check_deadlines(unsigned pace, const uint16_t *hdma) {
    SrGsuTiming t = fresh();
    sr_gsu_calendar(&t, 207, hdma, 225);
    t.cpu = 13;
    t.dma = 74;
    t.carry = 23;
    t.serialized = 101;
    t.concurrent = UINT32_MAX - 31u;
    probe_deadline(&t, 0);
    t.issued = 1;
    probe_deadline(&t, 0);
    reuse_deadline(&t, 0);

    sr_gsu_begin_run(&t);
    probe_deadline(&t, pace); /* no deferral yet */
    sr_gsu_retire_run(&t, pace, pace, false, false, t.start);
    CHECK(t.defer_for > 74 && t.overlap_start == UINT32_MAX - 31u);
    probe_deadline(&t, pace);
    probe_deadline(&t, pace + 1u);
    reuse_deadline(&t, pace); /* concurrent wraps before the grant */
    t.running = false;
    probe_deadline(&t, pace);
    t.running = true;
    sr_gsu_calendar(&t, 0, NULL, 0);
    probe_deadline(&t, pace); /* refreshed snapshot after calendar change */

    t.cpu = UINT32_MAX - 7u;
    t.dma = UINT32_MAX - 5u;
    probe_deadline(&t, 0); /* bias and counter both wrap */
    t.unavailable[lines] = period;
    probe_deadline(&t, 0); /* no time left */
    t.issued = 0;
    probe_deadline(&t, 0);
}

/* Compare the largest admitted prefix against one ordinary checkpoint
 * per head. Use small windows so even UINT32_MAX requests stop promptly.
 * The single-step API allows wrap, so stop before the biased sum reaches
 * the largest possible exclusive deadline. */
static void probe_repeats(const SrGsuTiming *t, unsigned pace) {
    const SrGsuDeadline d = sr_gsu_deadline(t, pace);
    const uint32_t values[] = {0, 1, 2, 3, 7, 15, 16, 17, 30, 31, 32, 33,
                               0x80000001u, UINT32_MAX};
    const unsigned count = sizeof values / sizeof values[0];
    SrGsuTiming plain, batched;
    for (unsigned i = 0; i < count; ++i)
    for (unsigned j = 0; j < count; ++j)
    for (unsigned k = 0; k < count; ++k) {
        uint32_t initial = values[i], repeat = values[j], requested = values[k];
        memcpy(&plain, t, sizeof plain);
        memcpy(&batched, t, sizeof batched);
        uint32_t n = 0;
        while (repeat && n < requested) {
            uint32_t elapsed = pace ? plain.concurrent - plain.overlap_start : sr_gsu_elapsed(&plain);
            uint32_t cost = n ? repeat : initial;
            if ((uint64_t)elapsed + cost >= UINT32_MAX || !sr_gsu_try_retire(&plain, cost, pace))
                break;
            ++n;
            CHECK(n <= 33);
        }
        uint32_t accepted = sr_gsu_try_repeats(&batched, &d, pace, initial, repeat, requested);
        CHECK(accepted == (n >= 2 ? n : 0));
        CHECK(memcmp(&batched, accepted ? &plain : t, sizeof batched) == 0);
    }
    SrGsuDeadline disabled = d;
    disabled.limit = 0;
    memcpy(&batched, t, sizeof batched);
    CHECK(!sr_gsu_try_repeats(&batched, &disabled, pace, 1, 1, 10));
    CHECK(!sr_gsu_try_repeats(&batched, &d, pace + 1u, 1, 1, 10));
    CHECK(memcmp(&batched, t, sizeof batched) == 0);
}

static void check_repeats(void) {
    SrGsuTiming t = fresh();
    t.issued = 1;
    t.dma = 74;
    t.serialized = 101;
    t.carry = 23;
    t.cpu = usable * lines - 33u - t.dma - t.serialized - t.carry;
    probe_repeats(&t, 0);
    t.running = true;
    t.overlap_start = UINT32_MAX - 21u;
    t.concurrent = UINT32_MAX - 6u; /* may wrap before the relative deadline */
    t.defer_for = 48;
    t.defer_pace = 925;
    probe_repeats(&t, 925);
    t.concurrent += 33u;
    probe_repeats(&t, 925); /* already due */

    t = fresh();
    t.cpu = UINT32_MAX - 32u;
    probe_repeats(&t, 0);
    /* The full and shortened prefixes below are too long to walk. */
    t.cpu = 0;
    SrGsuDeadline d = sr_gsu_deadline(&t, 0);
    CHECK(sr_gsu_try_repeats(&t, &d, 0, 0, 1, UINT32_MAX) == UINT32_MAX);
    CHECK(t.cpu == UINT32_MAX - 1u);
    t.cpu = 0;
    CHECK(sr_gsu_try_repeats(&t, &d, 0, 1, 1, UINT32_MAX) == UINT32_MAX - 1u);
    CHECK(t.cpu == UINT32_MAX - 1u);
}

int main(void) {
    for (unsigned i=0; i<1025u*line; ++i) CHECK(sr_gsu_line(i) == i/line);
    CHECK(sr_gsu_line(UINT32_MAX) == UINT32_MAX/line);
    const uint16_t short_table[] = {18, 42, 106};
    uint16_t heavy[225];
    for (unsigned i = 0; i < 225; ++i) heavy[i] = 18 + 8*(8 + 32 + 16);
    heavy[0] += 18 + 8*24; /* indirect setup plus eight four-byte transfers */
    check_calendar(0, NULL, 0);
    check_calendar(2*lines + 261, short_table, 3);
    check_calendar(0, heavy, 225);
    check_calendar(207, heavy, 225);
    check_period();
    check_repeats();
    const unsigned rates[] = {370, 925};
    for (unsigned i = 0; i < sizeof rates / sizeof rates[0]; ++i) {
        check_defer(rates[i], heavy);
        check_whole_run(rates[i], heavy, 7);
        check_whole_run(rates[i], NULL, 400);
        check_interrupted_run(rates[i]);
        check_period_credit(rates[i]);
        check_fused_retirement(rates[i]);
        check_deadlines(rates[i], heavy);
        check_launch(rates[i]);
        check_same_line(rates[i]);
        check_boundary(rates[i]);
    }
    return 0;
}
