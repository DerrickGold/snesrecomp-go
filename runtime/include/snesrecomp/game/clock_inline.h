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

static inline bool sr_clock_checkpoint_allowed(RtlGameExecutionCheckpointFunc *owner) {
    return g_sr_clock_gate.owner == owner && !g_sr_clock_gate.active &&
           !(g_sr_runner_event_mask & SR_EVENT_MASK_EXECUTION_BLOCK);
}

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
    void cpu_trace_block_clocked(CpuState *sr_ck_cpu, uint32 sr_ck_token) {  \
        if (sr_clock_checkpoint_allowed(&(owner_fn)) &&                      \
            (try_fn)(sr_ck_cpu, sr_ck_token)) {                              \
            sr_record_block_history(sr_ck_cpu, sr_ck_token);                 \
            return;                                                          \
        }                                                                    \
        sr_clock_checkpoint_fallback(sr_ck_cpu, sr_ck_token);                \
    }

/* The same for an owner that charges the constants of --clock-coarse
 * against a budget, with a shorter path for most blocks: the constant of
 * the pending block comes off the budget and this block becomes pending.
 * pending_token and budget are the owner's variables, and blocked is its
 * 256-byte table of PC low bytes that need try_fn.
 *
 * Arm only while unflagged blocks preserve the owner's scheduling state.
 * After a flagged block same_state tests whether that state still holds.
 * Before a flagged block settle may commit spent clocks and leave the rest
 * armed. It can be empty if every reader of the clock settles first.
 *
 * By default the runtime checks the gate before touching the budget.
 * The internal try function can be placed separately from the hot entry. */
void sr_clock_checkpoint_try(CpuState *cpu, uint32 token);
#define SR_DEFINE_COARSE_CLOCK_CHECKPOINT(owner_fn, try_fn, pending_token, budget, blocked, same_state, settle) \
    SR_DEFINE_COARSE_CLOCK_CHECKPOINT_IMPL(false, owner_fn, try_fn, pending_token, budget, blocked, (same_state), settle)

/* Opt in only if the owner controls every budget transition. Disarm before
 * yielding, changing owner, subscribing to block events or entering nested
 * guest code. Only the registered owner may rearm inside its own nested code,
 * where it alone counts the time. A miss still checks the runtime gate. */
#define SR_DEFINE_OWNED_COARSE_CLOCK_CHECKPOINT(owner_fn, try_fn, pending_token, budget, blocked, same_state, settle) \
    SR_DEFINE_COARSE_CLOCK_CHECKPOINT_IMPL(true, owner_fn, try_fn, pending_token, budget, blocked, (same_state), settle)

/* The settlement statement may itself expand to a comma expression. */
#define SR_DEFINE_COARSE_CLOCK_CHECKPOINT_IMPL(owned, owner_fn, try_fn, pending_token, budget, blocked, same_state, ...) \
    void cpu_trace_block_clocked(CpuState *sr_ck_cpu, uint32 sr_ck_token) {  \
        if (!(owned) && !sr_clock_checkpoint_allowed(&(owner_fn))) {         \
            sr_clock_checkpoint_fallback(sr_ck_cpu, sr_ck_token);            \
            return;                                                          \
        }                                                                    \
        const uint32 sr_ck_last = (pending_token), sr_ck_room = (budget);    \
        const uint32 sr_ck_clocks = (sr_ck_last & 0x7f000000u) >> 22;        \
        /* A missing cost wraps to a charge above any budget. */             \
        if (sr_ck_clocks - 1u < sr_ck_room && (sr_ck_token & 0x7f000000u) && \
            !(blocked)[sr_ck_token & 255u] &&                                \
            (!(sr_ck_last >> 31) || (same_state))) {                         \
            (budget) = sr_ck_room - sr_ck_clocks;                            \
            (pending_token) = sr_ck_token;                                   \
            if (sr_ck_token >> 31) { __VA_ARGS__; }                         \
            sr_record_block_history(sr_ck_cpu, sr_ck_token);                 \
            return;                                                          \
        }                                                                    \
        sr_clock_checkpoint_try(sr_ck_cpu, sr_ck_token);                     \
    }                                                                        \
    void sr_clock_checkpoint_try(CpuState *sr_ck_cpu, uint32 sr_ck_token) {  \
        if ((!(owned) || sr_clock_checkpoint_allowed(&(owner_fn))) &&        \
            (try_fn)(sr_ck_cpu, sr_ck_token)) {                              \
            sr_record_block_history(sr_ck_cpu, sr_ck_token);                 \
            return;                                                          \
        }                                                                    \
        sr_clock_checkpoint_fallback(sr_ck_cpu, sr_ck_token);                \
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
/* Only for proved, synchronous, observer-free register or WRAM loops.
 * BLOCK_CLOCK_VRAM additionally requires stopping before every video
 * observation. The caller supplies one exact lap in execution order,
 * with stable M/X, D and DB.
 * reserve_fn validates the whole path, including the incoming charge,
 * authorizes a prefix of 2..trips laps and leaves the last head pending.
 * On refusal it returns zero with no effects. Nothing in a successful
 * prefix can suspend, invoke an observer or fail after authorization.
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
