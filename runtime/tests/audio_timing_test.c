#include "snesrecomp/apu_packets.h"
#include "snesrecomp/platform_hooks.h"
#include "snesrecomp/game/bootstrap.h"
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/runtime.h"
#include "snes/snes.h"
#include "snes/saveload.h"
#include "runner_internal.h"
#include "runner_state_internal.h"
#include "snesrecomp/game/cpu.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

const DispatchEntry g_dispatch_table[] = {{0}};
const unsigned g_dispatch_table_count = 0;
static unsigned failures, depth, unlocks;
static uint64_t locked_cycle, max_chunk;
static bool measure_chunks, consume_on_unlock;
void RtlApuLock(void) {
    if (depth++ == 0 && g_snes) locked_cycle = apu_cycle_count(g_snes->apu);
}
void RtlApuUnlock(void) {
    if (depth == 0) abort();
    if (--depth != 0) return;
    ++unlocks;
    if (measure_chunks) {
        uint64_t cycles = apu_cycle_count(g_snes->apu) - locked_cycle;
        if (cycles > max_chunk) max_chunk = cycles;
    }
    if (consume_on_unlock) {
        consume_on_unlock = false;
        /* Model a callback taking the lock between producer chunks. */
        for (unsigned i = 0; i < 9000; ++i) apu_cycle(g_snes->apu);
    }
}
#define CHECK(x) do { if (!(x)) { fprintf(stderr, "audio timing %d: %s\n", __LINE__, #x); ++failures; } } while (0)

static bool consumed;
static unsigned queries;
static bool acknowledged(uint8_t port) {
    CHECK(port == 2);
    ++queries;
    return consumed;
}

static void remote_port_deadlines(void) {
    /* Compare with the eager handshake on either side of both clock
     * boundaries, including equal deadlines and a capped minimum dwell. */
    const uint64_t sample = (UINT64_C(1) << 32) + 256;
    const int offsets[] = {-129, -128, -127, -1, 0, 1, 127, 128, 129};
    for (unsigned c = 0; c < sizeof offsets / sizeof *offsets; ++c) {
        const uint64_t clock = sample + offsets[c];
        for (unsigned p = 0; p < sizeof offsets / sizeof *offsets; ++p) {
            const uint64_t previous = sample + offsets[p];
            for (unsigned i = 0; i < 16; ++i) {
                const bool hold = (i & 1) != 0;
                const unsigned lead = i & 2 ? 128 : 256;
                consumed = (i & 4) != 0;
                const bool live = (i & 8) != 0;
                const uint64_t expected = sr_apu_port_deadline(
                    sample, clock, previous, hold && !(live && consumed), 128, lead);
                const uint64_t delayed = sr_apu_port_deadline(
                    sample, clock, previous, hold, 128, lead);
                queries = 0;
                CHECK(sr_apu_port_deadline_with_ack(sample, clock, previous, hold,
                      128, lead, 2, live ? acknowledged : NULL) == expected);
                CHECK(queries == (live && delayed != (clock > sample ? clock : sample)));
            }
        }
    }
}

static void cadence(unsigned refresh, unsigned output_rate) {
    apu_reset(g_snes->apu);
    RtlSetAudioOutputRate((int)output_rate);
    uint64_t ticks = 0, rendered = 0;
    uint32_t highwater = 0;
    int16_t pcm[2048];
    /* Three minutes crosses the old ring saturation point. Presentation and
     * callback demand vary independently of the emulated NTSC tick clock. */
    for (uint64_t present = 1; present <= 180u * refresh; ++present) {
        const uint64_t due = present * 236250000u /
            ((uint64_t)refresh * 11u * 357366u);
        while (ticks < due) { RtlAdvanceApuTimeline(); ++ticks; }
        const uint32_t fill = g_snes->apu->dsp->sampleWrite -
                              g_snes->apu->dsp->sampleRead;
        if (fill > highwater) highwater = fill;
        const uint64_t wanted = present * output_rate / refresh;
        CHECK(wanted - rendered <= 1024u);
        RtlRenderAudio(pcm, (int)(wanted - rendered), 2);
        rendered = wanted;
    }
    CHECK(g_snes->apu->timelineTargetCycles ==
          ticks * UINT64_C(357366) * 5632u / 118125u);
    CHECK(highwater < 1100u);
    CHECK(g_snes->apu->dsp->sampleWrite - g_snes->apu->dsp->sampleRead < 550u);
    CHECK(g_snes->apu->sampleClock >= 180u * 32000u);
    CHECK(g_snes->apu->sampleClock <= 180u * 32000u + 550u);
}

typedef struct Saved { SaveLoadInfo base; size_t offset; uint8_t bytes[1024*1024]; } Saved;
static void transfer(SaveLoadInfo *info, void *data, size_t size) {
    Saved *saved = (Saved *)info;
    if (size > sizeof(saved->bytes) - saved->offset) { info->failed = true; return; }
    if (info->saving) memcpy(saved->bytes + saved->offset, data, size);
    else memcpy(data, saved->bytes + saved->offset, size);
    saved->offset += size;
}
static void continuation(void) {
    apu_reset(g_snes->apu);
    measure_chunks = consume_on_unlock = true;
    max_chunk = unlocks = 0;
    RtlAdvanceApuTimeline();
    measure_chunks = false;
    CHECK(max_chunk <= 256u && unlocks > 1u);
    CHECK(apu_cycle_count(g_snes->apu) == 17038u);
    Saved *saved = calloc(1, sizeof(*saved));
    CHECK(saved != NULL);
    if (!saved) return;
    saved->base = (SaveLoadInfo){.func=transfer, .saving=true, .portable=true, .format_version=14};
    apu_saveload(g_snes->apu, &saved->base);
    CHECK(!saved->base.failed);
    const size_t size = saved->offset;
    RtlAdvanceApuTimeline();
    const uint64_t target = g_snes->apu->timelineTargetCycles;
    const uint32_t remainder = g_snes->apu->timelineCycleRemainder;
    saved->offset = 0; saved->base.saving = false;
    apu_saveload(g_snes->apu, &saved->base);
    CHECK(!saved->base.failed && saved->offset == size);
    RtlAdvanceApuTimeline();
    CHECK(g_snes->apu->timelineTargetCycles == target && target == 34077u);
    CHECK(g_snes->apu->timelineCycleRemainder == remainder);
    free(saved);
}

static void exact_callback_demand(void) {
    static const unsigned sizes[] = {1, 7, 8, 9, 31, 512};
    int16_t pcm[512 * 2];
    consume_on_unlock = false;
    for (unsigned phase = 0; phase < 32; ++phase) {
        for (unsigned i = 0; i < sizeof(sizes) / sizeof(sizes[0]); ++i) {
            apu_reset(g_snes->apu);
            RtlSetAudioOutputRate(32000);
            for (unsigned c = 0; c < phase; ++c) apu_cycle(g_snes->apu);
            max_chunk = 0;
            measure_chunks = true;
            RtlRenderAudio(pcm, (int)sizes[i], 2);
            measure_chunks = false;
            /* Unity-rate resampling needs exactly two lookahead samples.
             * No batch may run past that demand, even from a partial sample. */
            CHECK(apu_cycle_count(g_snes->apu) == (sizes[i] + 2u) * 32u);
            CHECK(g_snes->apu->dspSlot == 0);
            CHECK(g_snes->apu->dsp->sampleWrite == sizes[i] + 2u);
            CHECK(g_snes->apu->dsp->sampleRead == sizes[i]);
            CHECK(max_chunk <= 256u);
        }
    }
}

static void synchronous_transfer(void) {
    apu_reset(g_snes->apu);
    consume_on_unlock = false;
    RtlAdvanceApuTimeline();
    const uint32_t remainder = g_snes->apu->timelineCycleRemainder;
    /* Hardware polling can run a long upload between two host ticks. */
    apu_runCycles(g_snes->apu, 50000u);
    Apu *apu = g_snes->apu;
    const uint64_t cycles = apu_cycle_count(apu);
    const uint16_t pc = apu->spc->pc;
    const uint32_t produced = apu->dsp->sampleWrite;
    apu_schedulePortWrite(apu, 0, 0x34, apu->sampleClock + 100u);
    const unsigned queued = apu->portQTail - apu->portQHead;
    CHECK(produced > apu->dsp->sampleRead);
    RtlFinishSynchronousApuTransfer();
    CHECK(apu_cycle_count(apu) == cycles && apu->spc->pc == pc);
    CHECK(apu->timelineTargetCycles == cycles);
    CHECK(apu->timelineCycleRemainder == remainder);
    CHECK(apu->dsp->sampleWrite == produced && apu->dsp->sampleRead == produced);
    CHECK(apu->portQTail - apu->portQHead == queued && apu->inPorts[0] != 0x34);
    uint32_t next_remainder = remainder;
    const uint32_t next_cycles = RtlAudioNextTickCycles(&next_remainder);
    RtlAdvanceApuTimeline();
    CHECK(apu_cycle_count(apu) == cycles + next_cycles);
    CHECK(apu->timelineCycleRemainder == next_remainder);
    CHECK(apu->inPorts[0] == 0x34);
}

#if defined(SNESRECOMP_PLATFORM_HOOKS)
static unsigned external_runs, policy_calls;
static uint64_t external_cycles;
static void advance_external(uint32_t cycles) {
    ++external_runs;
    external_cycles += cycles;
}
static void observe_port(Apu *apu, uint8_t port, uint8_t value) {
    CHECK(port == 1 && value == 0x52 && apu->sampleClock == 8);
    ++policy_calls;
}
static void external_timeline(void) {
    Apu *apu = g_snes->apu;
    for (unsigned policy = 0; policy < 2; ++policy) {
        SrApuBackend backend = {.run = advance_external,
                                .port_write = policy ? observe_port : NULL};
        apu_reset(apu);
        external_runs = policy_calls = external_cycles = 0;
        g_sr_apu_backend = &backend;
        apu_recordExternalPortWrite(apu, 1, 0x52, 1);
        apu_recordExternalPortWrite(apu, 2, 0x61, 533);
        RtlAdvanceApuTimeline();
        CHECK(external_runs == (SNESRECOMP_COALESCE_EXTERNAL_APU && !policy ? 1u : 67u));
        CHECK(external_cycles == 17038u && apu_cycle_count(apu) == external_cycles);
        CHECK(apu->sampleClock == 532 && apu->dspSlot == 14);
        CHECK(apu->inPorts[1] == 0x52 && apu->inPorts[2] != 0x61);
        CHECK(apu->portQTail - apu->portQHead == 1 && policy_calls == policy);
        g_sr_apu_backend = NULL;
    }
    apu_reset(apu);
}
#endif

int main(void) {
    uint8_t *wram = calloc(1, 0x20000);
    g_snes = snes_init(wram);
    if (!g_snes) return 1;
#if defined(SNESRECOMP_PLATFORM_HOOKS)
    external_timeline();
#endif
    remote_port_deadlines();
    continuation();
    exact_callback_demand();
    synchronous_transfer();
    cadence(60, 44100);
    cadence(90, 48000);
    cadence(120, 48000);
    snes_free(g_snes); g_snes = NULL; free(wram);
    return failures ? 1 : 0;
}
