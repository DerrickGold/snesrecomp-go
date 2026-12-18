#ifndef SNESRECOMP_GAME_CLOCK_INLINE_H
#define SNESRECOMP_GAME_CLOCK_INLINE_H

#include "snesrecomp/game/trace.h"
#include "snesrecomp/game/generated_support.h"

/* Commit history only after a checkpoint returns. An interrupt can publish
 * its own blocks while the interrupted guest entry is suspended. */
static inline void sr_record_block_history(const CpuState *cpu, uint32 pc24) {
    unsigned slot = g_sr_block_index++ & kRuntimeBlockTraceRingMask;
    g_sr_block_ring[slot] = pc24 & 0xffffffu;
#if SNESRECOMP_TRACE || SNESRECOMP_BLOCK_TRACE_AUX
    g_sr_block_aux[slot] = ((uint32)(cpu->x_flag & 1u) << 17) |
                           ((uint32)(cpu->m_flag & 1u) << 16) | cpu->X;
    g_sr_block_stack[slot] = cpu->S;
#else
    (void)cpu;
#endif
}

#if SNESRECOMP_BLOCK_CLOCK_INLINE && SNESRECOMP_BLOCK_CLOCK_HINTS && \
    !SNESRECOMP_TRACE && SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_FULL
#define SR_CLOCK_INLINE_ENABLED 1
#include "snesrecomp/game.h"
#include "snesrecomp/runner.h"

#ifdef __cplusplus
extern "C" {
#endif
/* Runtime-owned. The adapter must only read these via the guard below. */
typedef struct {
    RtlGameExecutionCheckpointFunc *owner;
    uint8 active;
} SrClockCheckpointGate;
extern SrClockCheckpointGate g_sr_clock_gate;
extern SrEventMask g_sr_runner_event_mask;
void sr_clock_checkpoint_fallback(CpuState *cpu, uint32 token);
#ifdef __cplusplus
}
#endif

/* Define this once, in the adapter TU that owns the normal checkpoint.
 * owner_fn must name a defined, non-weak function. Its address cannot
 * match a null gate when the runtime has no registered checkpoint.
 * The fast function receives the original token directly. It may advance
 * private timing state only on success, when doing so fully implements this
 * owner's checkpoint. It must never suspend, reenter the runtime, modify the
 * CPU, or call observers. On false, leave everything for the ordinary callback.
 * The runtime handles unregistered or changed owners, nested callbacks,
 * suspended host execution and subscribed observers through that same path. */
#define SR_DEFINE_CLOCK_CHECKPOINT(owner_fn, try_fn)                         \
    void cpu_trace_block_clocked(CpuState *cpu, uint32 token) {              \
        if (g_sr_clock_gate.owner == &(owner_fn) &&                         \
            !g_sr_clock_gate.active &&                                      \
            !(g_sr_runner_event_mask & SR_EVENT_MASK_EXECUTION_BLOCK) &&     \
            (try_fn)(cpu, token)) {                                         \
            sr_record_block_history(cpu, token);                             \
            return;                                                         \
        }                                                                   \
        sr_clock_checkpoint_fallback(cpu, token);                            \
    }

#if SR_CLOCK_WINDOWS_ENABLED
/* Define alongside the ordinary checkpoint. open_fn must either decline
 * without effects or accept the initial checkpoint and supply an inclusive
 * clock budget and a stable 256-byte exclusion table indexed by PC low byte.
 * All heads requiring special handling must be excluded. close_fn commits
 * used clocks and the last pending token and widths without suspending. */
#define SR_DEFINE_CLOCK_WINDOW(owner_fn, open_fn, close_fn)                   \
    int sr_clock_window_open(CpuState *cpu, uint32 token, SrClockWindow *w) { \
        if (!cpu || !w || cpu->m_flag > 1u || cpu->x_flag > 1u ||            \
            g_sr_clock_gate.owner != &(owner_fn) || g_sr_clock_gate.active || \
            (g_sr_runner_event_mask & ~SR_EVENT_MASK_ERROR) ||                \
            !(open_fn)(cpu, token, w)) return 0;                              \
        w->used = 0;                                                         \
        w->token = token;                                                    \
        w->mx = 2u * cpu->m_flag + cpu->x_flag;                              \
        sr_record_block_history(cpu, token);                                 \
        return 1;                                                            \
    }                                                                        \
    int sr_clock_window_next(SrClockWindow *w, uint32 token, unsigned mx,      \
                             uint32 clocks) {                                \
        if (mx > 3u || clocks > w->available - w->used ||                    \
            w->blocked[token & 255u]) return 0;                              \
        w->used += clocks;                                                   \
        w->token = token;                                                    \
        w->mx = mx;                                                          \
        sr_record_block_history(NULL, token);                                \
        return 1;                                                            \
    }                                                                        \
    void sr_clock_window_close(SrClockWindow *w) { (close_fn)(w); }
#endif

#if SNESRECOMP_BLOCK_CLOCK_LOOPS
/* Only for proved, synchronous, observer-free WRAM loops. The caller
 * supplies one exact lap in execution order, with stable M/X, D and DB.
 * reserve_fn validates the whole path, including the incoming charge,
 * authorizes a prefix of 2..trips laps and leaves the last head pending.
 * On refusal it returns zero with no effects. Nothing in a successful
 * prefix can suspend, invoke the runtime or fail after authorization.
 * Only the last ring's worth of PCs survives. Skip whole overwritten
 * laps but advance the cursor by exactly the same unsigned distance. */
#define SR_DEFINE_CLOCK_LOOP(owner_fn, reserve_fn)                            \
    unsigned sr_clock_try_loop(CpuState *cpu, const uint32 *heads,            \
                               unsigned length, unsigned trips) {             \
        if (!cpu || !heads || !length || length > 8u ||                      \
            trips < 2u || trips > 65536u || SNESRECOMP_BLOCK_TRACE_AUX ||    \
            g_sr_clock_gate.owner != &(owner_fn) || g_sr_clock_gate.active || \
            (g_sr_runner_event_mask & (SR_EVENT_MASK_EXECUTION_BLOCK |       \
                SR_EVENT_MASK_MEMORY_WRITE | SR_EVENT_MASK_REGISTER_ACCESS))) \
            return 0;                                                        \
        const unsigned accepted = (reserve_fn)(cpu, heads, length, trips);    \
        if (!accepted) return 0;                                             \
        unsigned keep = kRuntimeBlockTraceRingCapacity;                      \
        if (accepted > keep) {                                               \
            g_sr_block_index += (accepted - keep) * length;                  \
        } else {                                                             \
            keep = accepted;                                                 \
        }                                                                    \
        for (unsigned j = 0; j < keep; ++j)                                  \
            for (unsigned i = 0; i < length; ++i)                            \
                sr_record_block_history(cpu, heads[i]);                       \
        return accepted;                                                     \
    }
#endif
#else
#define SR_CLOCK_INLINE_ENABLED 0
#endif
#endif
