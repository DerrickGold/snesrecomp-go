#ifndef SNESRECOMP_GAME_SCRIPT_H
#define SNESRECOMP_GAME_SCRIPT_H

#include "snesrecomp/game/compiled_entry.h"
#include "snesrecomp/game/cpu.h"
#if SNESRECOMP_COMPACT_SHIPPING
#include "snesrecomp/game/generated_support.h"
#endif

#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_MINIMAL_ACTIVATION_STACK && \
    SNESRECOMP_FAST_BUS > 1 && SNESRECOMP_FAST_WRAM_CALLS && \
    !SNESRECOMP_SEMANTIC_DISPATCH_TRACE && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && \
    !SNESRECOMP_WATCHDOG && !SNESRECOMP_COUNT_WATCHDOG_HEADERS && !SNESRECOMP_ROM_SHADOW && \
    SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST
#define SR_SCRIPT_FAST 1
#else
#define SR_SCRIPT_FAST 0
#endif

#ifdef __cplusplus
extern "C" {
#endif

/* Admission for generated short-call script fragments, before guest effects.
 * The caller checks PB/DB, the script words, every effective address, and
 * stack aliasing. Reserve depth nested activations and 32 bytes of low WRAM.
 * Stop or recheck after any opaque callback. */
bool sr_script_available(CpuState *cpu, unsigned depth);

#if SNESRECOMP_COMPACT_SHIPPING
/* A port can expressly authorize a conditional short-RTS leaf after a
 * successful sr_script_available check, with no intervening observer or
 * opaque operation. The generator must prove the exact public M0X0 entry
 * and guard all stack and addressing preconditions. Root and nested calls
 * have already written a real two-byte return. A pure predicate may check
 * the current S/HRV slot and reject an incompatible enclosing scope. The
 * body may update guest state and latest block, but cannot inspect frames,
 * transfer control, unwind, reenter, or run observers. It must consume
 * exactly two bytes with NORMAL and preserve native wide binary mode,
 * direct page zero, PB, DB, host return validity and the RAM binding.
 * A violation after effects is fatal. Only a decline (-2) may fall back.
 * A successful leaf (-1) needs no subsequent pop or call_leave. */
#if defined(__GNUC__) || defined(__clang__)
__attribute__((always_inline))
#endif
static inline int sr_script_leaf_rts(CpuState *cpu, uint32 target,
                                     bool (*ready)(CpuState *, RecompCompiledEntry),
                                     RecompReturn (*body)(CpuState *, RecompCompiledEntry)) {
#if SR_SCRIPT_FAST
    const int slot = g_recomp_stack_top;
    if (!cpu || !ready || !body || slot <= 0 || slot >= kRuntimeRecompStackCapacity ||
        cpu->host_return_valid != 1 || cpu->S >= 0x1ffeu || (target >> 16) != cpu->PB ||
        cpu->m_flag || cpu->x_flag || cpu->emulation || cpu->D || cpu->_flag_D || !cpu->ram)
        return -2;
    const RecompCompiledEntry entry = {target, 0, 0};
    const uint16 stack = cpu->S;
    const uint8 data_bank = cpu->DB;
    uint8 *const ram = cpu->ram;
    const uint16 prior_s = g_cpu_entry_s[slot];
    const uint8 prior_hrv = g_cpu_entry_hrv[slot];
    RecompStackPush(NULL);
    g_cpu_entry_s[slot] = stack;
    g_cpu_entry_hrv[slot] = 1;
    const bool accepted = ready(cpu, entry);
    if (accepted) {
        const RecompReturn result = body(cpu, entry);
        /* Replaying after a committed hardware or guest write is unsafe. */
        if (result != RECOMP_RETURN_NORMAL || cpu->S != stack + 2u ||
            g_recomp_stack_top != slot + 1 || cpu->host_return_valid != 1 ||
            (target >> 16) != cpu->PB || cpu->DB != data_bank || cpu->ram != ram ||
            cpu->emulation || cpu->m_flag || cpu->x_flag || cpu->D || cpu->_flag_D)
            abort();
    }
    RecompStackPop();
    g_cpu_entry_s[slot] = prior_s;
    g_cpu_entry_hrv[slot] = prior_hrv;
    return accepted ? -1 : -2;
#else
    (void)cpu; (void)target; (void)ready; (void)body;
    return -2;
#endif
}

/* A real short JSR has already pushed its two bytes and set HRV=1. S is the
 * child entry stack, entry_s is the caller's original entry stack, and jsr
 * names the JSR even when site names a subsequent indexed jump. Resume the
 * live target exactly once. Return -1 on normal completion, otherwise the
 * status the parent wrapper propagates after retiring its own activation.
 * Neither helper pops the parent or performs its pending register pulls. */
int sr_script_resume(CpuState *cpu, uint32 target, uint32 site, uint16 entry_s, uint32 jsr);

/* Same prepared frame, with an optional handoff after one real public
 * dispatch. The wrapper runs its predicate and either arm exactly once.
 * Only -3 writes the two outputs. Continue at that target and source with
 * the same pushed return, or use sr_script_resume there with the original
 * jsr. Reload guest state and invalidate all pre-callback facts on rejoin.
 * Every other result is already complete, just as for sr_script_resume. */
int sr_script_resume_next(CpuState *cpu, uint32 target, uint32 site,
                          uint16 entry_s, uint32 jsr, uint32 *next_target, uint32 *next_site);

#if SR_SCRIPT_FAST
/* A hint into the immutable wide dispatch registry. The tagged address is
 * the complete guest PC with a nonzero rejoin ordinal in the high byte
 * for generated continuations. Public-only roots have ordinal zero.
 * A miss (including a reordered registry) keeps normal dispatch. */
typedef struct SrScriptRoute {
    uint32 tag, row;
} SrScriptRoute;
/* An exact generated wrapper, split immediately after its conditional.
 * The predicate is opaque. On rejection the decoded arm inherits both its
 * mutations and the original activation, including its packed entry S/HRV.
 * The high byte of a public row is a one-based binding index, or zero. */
typedef struct SrScriptBinding {
    RecompReturn (*entry)(CpuState *);
    bool (*ready)(CpuState *, RecompCompiledEntry);
    RecompReturn (*body)(CpuState *, RecompCompiledEntry);
    RecompReturn (*declined)(CpuState *, uint32 entry_context);
    /* Optional owner-local pair. A false result means the predicate has
     * already declined. Only the decoded arm may run after that point. */
    bool (*invoke)(CpuState *, uint32 pc, RecompReturn *result);
} SrScriptBinding;
typedef struct SrScriptRoutes {
    const SrScriptRoute *slots;
    uint32 multiplier;
    unsigned shift;
    const SrScriptBinding *bindings;
    unsigned binding_count;
    /* Keep the original driver for tails without a compiled rejoin. */
    bool compiled_only;
} SrScriptRoutes;
typedef struct SrScriptExit {
    uint32 target, site, ordinal;
} SrScriptExit;
/* A NULL out allows prepared bindings, but forbids handing a tail back
 * to generated code. The current paired driver must finish that child. */
int sr_script_resume_routed(CpuState *cpu, uint32 target, uint32 site,
                            uint16 entry_s, uint32 jsr, SrScriptExit *out,
                            int admitted_root, const SrScriptRoutes *routes);

/* Same completed-child protocol as sr_script_child below. Routes may
 * identify a prepared child entry but their ordinals belong to the parent. */
int sr_script_child_routed(CpuState *cpu, uint32 target, uint32 site, uint32 jsr,
                           uint16 entry_s, uint32 outer_jsr, uint32 outer_target,
                           uint32 suffix_site, uint16 suffix_base, unsigned increments,
                           const SrScriptRoutes *routes);

/* Generator-only entry. Use admitted_root only for the initial opaque
 * root immediately following admission and the unobserved short push.
 * Never reuse that proof past a guest operation or C predicate. */
int sr_script_resume_checked(CpuState *cpu, uint32 target, uint32 site,
                             uint16 entry_s, uint32 jsr, uint32 *next_target,
                             uint32 *next_site, int admitted_root);
#endif

/* For an admitted script only, after outer JSR, PHX (wide), inner JSR.
 * No synthetic parent is live. Materialize the outer handler and resume the
 * opaque child once. -1 means continue in the script with X still on the
 * guest stack. -2 means the outer PLX, INXs and indexed tail were completed
 * by the runtime. Nonnegative status propagates out of the outer call. */
int sr_script_child(CpuState *cpu, uint32 target, uint32 site, uint32 jsr,
                    uint16 entry_s, uint32 outer_jsr, uint32 outer_target,
                    uint32 suffix_site, uint16 suffix_base, unsigned increments);

#endif

/* Same prepared frame. The generator proves an exact public conditional
 * source hook at target with M=X=0. The predicate must be side-effect-free.
 * -2 declines before any guest effects, allowing sr_script_resume or the
 * original body. After admission the ordinary short-call result applies. */
int sr_script_hle(CpuState *cpu, uint32 target, uint32 jsr, uint16 entry_s,
                  bool (*ready)(CpuState *, RecompCompiledEntry),
                  RecompReturn (*body)(CpuState *, RecompCompiledEntry));

/* Additionally return -3 for a committed ordinary tail whose next handler
 * can reuse this exact prepared child frame. Only then are both PC24 outputs
 * written. The caller must continue there, or resume once using these PCs
 * and the original jsr. Passing NULL for either output disables handoff. */
int sr_script_hle_next(CpuState *cpu, uint32 target, uint32 jsr, uint16 entry_s,
                       bool (*ready)(CpuState *, RecompCompiledEntry),
                       RecompReturn (*body)(CpuState *, RecompCompiledEntry),
                       uint32 *next_target, uint32 *next_site);

#ifdef __cplusplus
}
#endif
#endif
