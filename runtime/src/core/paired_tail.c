#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/script.h"
#include "snesrecomp/game/trace.h"
#include "paired_tail_internal.h"
#include "runner_internal.h"
#include <stddef.h>

static RecompReturn dispatch_paired_tail(CpuState *cpu, uint32 pc24,
    uint16 entry_stack, uint8 hrv, uint32 source_pc24,
    bool preserve_live_transport, uint8 live_hrv, uint8 live_pb,
    uint32 native_leaf_pc, SrNativeContinuationLeaf native_leaf,
    uint64 hle_request_serial);
static RecompReturn paired_tail_plain(CpuState *cpu, uint32 pc24,
    uint16 entry_stack, uint8 hrv, uint32 source_pc24);
static RecompReturn paired_tail_resolved(CpuState *cpu, uint32 pc24,
    uint16 entry_stack, uint8 hrv, uint32 source_pc24,
    uint32 leaf_key, SrNativeContinuationLeaf leaf);

/* Physical completion is a one-body boundary, even for inherited HRV0. Keep
 * the real C caller/scopes alive until the selected leaf's RTS/RTL decides all
 * onward control. Generic continuation adoption below remains unchanged.
 * A nonzero hle_request_serial names the HLE request that already installed
 * this completion; it is rewritten in place under that serial. */
static RecompReturn dispatch_physical_footer(CpuState *cpu, uint32 pc24,
        uint32 source_pc24, const SrTailcallEntryContext *context,
        uint64 hle_request_serial) {
    if (hle_request_serial != 0)
        sr_reinstall_hle_tail_context(hle_request_serial, context->entry_stack,
            context->inherited_hrv, true, true, context->live_hrv, context->live_pb);
    else
        sr_inherit_physical_footer_context(context->entry_stack, context->inherited_hrv,
                                           context->live_hrv, context->live_pb);
    sr_set_native_continuation_leaf(context->native_leaf_pc, context->native_leaf);
    const uint64 token = sr_tailcall_context_token();
    const RecompReturn result = sr_dispatch_once_from(cpu, pc24, context->entry_stack,
                                                     source_pc24);
    /* An outward leaf may have replaced the context. Never erase its token. */
    sr_discard_tailcall_context(token);
    return result;
}

RecompReturn cpu_dispatch_physical_footer_from(CpuState *cpu, uint32 pc24,
        RecompReturn (*footer)(CpuState *cpu), uint16 entry_stack, uint8 inherited_hrv,
        uint32 source_pc24) {
    if (cpu == NULL || footer == NULL) return RECOMP_RETURN_NORMAL;
    const SrTailcallEntryContext context = {
        .entry_stack = entry_stack, .inherited_hrv = inherited_hrv,
        .live_hrv = cpu->host_return_valid, .live_pb = cpu->PB,
        .preserve_live_transport = true, .physical_footer = true,
        .native_leaf_pc = pc24, .native_leaf = footer};
    return dispatch_physical_footer(cpu, pc24, source_pc24, &context, 0);
}

RecompReturn cpu_finish_hle_threaded_return(CpuState *cpu, RecompReturn result,
        uint16 entry_stack, uint8 hrv) {
#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_MINIMAL_ACTIVATION_STACK && \
    !SNESRECOMP_SEMANTIC_DISPATCH_TRACE && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER
    if (!g_hle_tail_request_depth || g_hle_tail_request_depth != g_recomp_stack_top + 1)
        return result;
    /* A plain HLE request already installed this exact transfer. With the
     * same active driver and unmoved S, the ordinary path would just rewrite
     * the context in place under its original serial and hand the request up.
     * Consume only the wrapper's ownership, leaving the entry token live. */
    if (result == RECOMP_RETURN_TAILCALL && sr_plain_hle_handoff(cpu, entry_stack, hrv) &&
        !sr_runner_event_enabled(SR_EVENT_MASK_DYNAMIC_DISPATCH | SR_EVENT_MASK_EXECUTION_BLOCK |
            SR_EVENT_MASK_RECOMP_FUNCTION)) {
        SR_CALL_STAT(SR_STAT_PAIRED_HANDED_UP);
        sr_tail_request(g_tailcall_pc24, entry_stack, g_tailcall_src24);
        return result;
    }
#endif
    return cpu_finish_hle_return(cpu, result, entry_stack, hrv);
}

RecompReturn cpu_finish_hle_return(CpuState *cpu, RecompReturn result,
        uint16 entry_stack, uint8 hrv) {
    SrTailcallEntryContext context;
    uint64 request_serial = 0;
    if (!sr_take_hle_tail_request(g_recomp_stack_top + 1, &context, &request_serial))
        return result;
    if (result != RECOMP_RETURN_TAILCALL) {
        /* Invalid HLE implementations must not poison a later unrelated call. */
        (void)cpu_take_tailcall_return_context(NULL, NULL);
        return result;
    }
    /* The request already installed this transfer's context; the driver
     * rewrites it in place so the transfer keeps the request's single token. */
    if (context.physical_footer)
        return dispatch_physical_footer(cpu, g_tailcall_pc24, g_tailcall_src24, &context,
                                        request_serial);
    if (!hrv) return result;
    return dispatch_paired_tail(cpu, g_tailcall_pc24, entry_stack, hrv,
        g_tailcall_src24, context.preserve_live_transport, context.live_hrv, context.live_pb,
        context.native_leaf_pc, context.native_leaf, request_serial);
}

/* Keep dispatch-dependent code in its own archive member. Device-only SDK
 * consumers must not acquire a generated dispatch-table link dependency. */
#ifdef SNESRECOMP_PTAIL_STATS
uint32_t g_sr_ptail_stats[256][3];  /* source, target, count; open addressing */
static void ptail_count_stats(uint32 source, uint32 target) {
    uint32_t h = (source * 2654435761u ^ target * 40503u) >> 24;
    for (int i = 0; i < 256; i++, h = (h + 1) & 255u) {
        uint32_t *e = g_sr_ptail_stats[h];
        if (e[2] == 0) { e[0] = source; e[1] = target; }
        if (e[0] == source && e[1] == target) { e[2]++; return; }
    }
}
#endif
static inline RecompReturn tail_transfer(CpuState *cpu, uint32 entry, uint32 target,
                                        uint32 source_pc24, SrNativeContinuationLeaf leaf,
                                        bool resolved) {
    const uint16 entry_stack = (uint16)entry;
    const uint8 hrv = (uint8)(entry >> 16);
    SR_CALL_STAT(hrv ? SR_STAT_TAIL_OWNED : SR_STAT_TAIL_UNOWNED);
    if (target & 0x1000000u)
        target = ((uint32)cpu->PB << 16) | (uint16)target;
    const uint32 leaf_key = leaf == NULL ? 0 : resolved ? sr_resolved_leaf_key(cpu, target)
                                             : target & 0xffffffu;
    if (!hrv) {
        cpu->host_return_valid = hrv;
        sr_tail_inherit_return_context(entry_stack, hrv);
        if (leaf != NULL) {
            g_tailcall_context.native_leaf_pc = leaf_key;
            g_tailcall_context.native_leaf = leaf;
        }
        sr_tail_request(target, entry_stack, source_pc24);
        RecompStackPop();
        return RECOMP_RETURN_TAILCALL;
    }
    RecompStackPop();
#ifdef SNESRECOMP_PTAIL_STATS
    ptail_count_stats(source_pc24, target);
#endif
    if (leaf != NULL)
        return paired_tail_resolved(cpu, target, entry_stack, hrv, source_pc24,
                                    leaf_key, leaf);
    return paired_tail_plain(cpu, target, entry_stack, hrv, source_pc24);
}

SNESRECOMP_HOT_CODE(sr_tail_transfer)
NOINLINE RecompReturn sr_tail_transfer(CpuState *cpu, uint32 entry, uint32 target, uint32 source_pc24) {
    return tail_transfer(cpu, entry, target, source_pc24, NULL, false);
}

/* The generator chose this body, perhaps one it proved equal at the live
 * widths. The registry might have no row for those, so never go back to it.
 * Programs have thousands of these jumps. A fifth argument would go through
 * the stack on 32-bit ARM and cost each of them its sibling call, so the
 * source is the block that jumped, which the runtime knows by itself. */
SNESRECOMP_HOT_CODE(sr_tail_transfer_to)
NOINLINE RecompReturn sr_tail_transfer_to(CpuState *cpu, uint32 entry, uint32 target,
                                          RecompReturn (*body)(CpuState *cpu)) {
    /* The emitter installed PB before the handoff. A word table may
     * select the live mirror of the bank that names the compiled body.
     * Use that bank for both the deferred PC and the known body's key. */
    return tail_transfer(cpu, entry, target | 0x1000000u, sr_last_guest_block(), body, false);
}

SNESRECOMP_HOT_DISPATCH(sr_indirect_tail_transfer)
RecompReturn sr_indirect_tail_transfer(CpuState *cpu, uint32 entry,
                                      uint32 target, uint32 source_pc24) {
    if ((uint8)(entry >> 16) && cpu_accept_indirect_return(cpu, (uint16)entry, target)) {
        cpu_trace_resolved_dispatch(cpu, target, source_pc24);
        RecompStackPop();
        return RECOMP_RETURN_NORMAL;
    }

    const SrNativeContinuationLeaf leaf = sr_lookup_indirect_dispatch(cpu, target);
    if (leaf == NULL) {
        cpu_trace_trapped_dispatch(cpu, target, source_pc24);
        RecompStackPop();
        return cpu_trace_unresolved_indirect_jump(cpu, source_pc24);
    }
#if SNESRECOMP_SEMANTIC_DISPATCH_TRACE
    cpu_trace_resolved_dispatch(cpu, target, source_pc24);
#endif
    cpu->PB = (uint8)(target >> 16);
#if !SNESRECOMP_SEMANTIC_DISPATCH_TRACE
    if (!sr_runner_event_enabled(SR_EVENT_MASK_DYNAMIC_DISPATCH))
        return tail_transfer(cpu, entry, target, source_pc24, leaf, true);
#endif
    return sr_tail_transfer(cpu, entry, target, source_pc24);
}

#if defined(__GNUC__) || defined(__clang__)
#define PAIRED_TAIL_INLINE static inline __attribute__((always_inline))
#else
#define PAIRED_TAIL_INLINE static inline
#endif

PAIRED_TAIL_INLINE RecompReturn paired_tail_body(CpuState *cpu, uint32 pc24,
        uint16 entry_stack, uint8 hrv, uint32 source_pc24,
        bool preserve_live_transport, uint8 live_hrv, uint8 live_pb,
        uint32 native_leaf_pc, SrNativeContinuationLeaf native_leaf,
        uint64 hle_request_serial, bool direct_first);

#if SNESRECOMP_COMPACT_SHIPPING
/* A generated script already pushed a real two-byte return, read the
 * table and perhaps followed one or more indexed jumps. Do not repeat any
 * guest effects, pull a caller's saved X, or retire the parent wrapper. */
#ifdef SNESRECOMP_COMPACT_COLD_ATTRIBUTES
SNESRECOMP_COMPACT_COLD_ATTRIBUTES
#endif
NOINLINE int sr_script_resume(CpuState *cpu, uint32 target, uint32 site,
                              uint16 entry_s, uint32 jsr) {
    CpuReturnScope scope;
    const uint16 stack = cpu->S;
    const uint32 continuation = (jsr & 0xff0000u) | (uint16)(jsr + 3u);
    cpu_return_scope_begin(&scope, cpu, continuation, entry_s, 2u);
    const SrNativeContinuationLeaf leaf = sr_lookup_indirect_dispatch(cpu, target);
    RecompReturn result;
    if (!leaf) {
        if (site == jsr) {
            cpu_return_scope_end(&scope);
            cpu_trace_trapped_dispatch(cpu, target, site);
            return (int)cpu_trace_unresolved_goto_trap(cpu, site, target,
                "unresolved indirect JSR target", "AOT call registry");
        }
        cpu_trace_trapped_dispatch(cpu, target, site);
        result = cpu_trace_unresolved_indirect_jump(cpu, site);
    } else {
#if SNESRECOMP_SEMANTIC_DISPATCH_TRACE
        cpu_trace_resolved_dispatch(cpu, target, site);
#endif
        if (site != jsr) cpu->PB = (uint8)(target >> 16);
#if !SNESRECOMP_SEMANTIC_DISPATCH_TRACE
        if (!sr_runner_event_enabled(SR_EVENT_MASK_DYNAMIC_DISPATCH)) {
            result = paired_tail_resolved(cpu, target, stack, 1u, site,
                                          sr_resolved_leaf_key(cpu, target), leaf);
        } else
#endif
        {
            result = cpu_dispatch_paired_tail_from(cpu, target, stack, 1u, site);
        }
    }
    return sr_call_leave(cpu, &scope, result, (uint16)(stack + 2u));
}

#if SR_SCRIPT_FAST
int sr_script_resume_checked(CpuState *cpu, uint32 target, uint32 site,
                             uint16 entry_s, uint32 jsr, uint32 *next_target,
                             uint32 *next_site, int admitted_root) {
    if (!next_target || !next_site || next_target == next_site)
        return sr_script_resume(cpu, target, site, entry_s, jsr);
    SrScriptExit out;
    int result = sr_script_resume_routed(cpu, target, site, entry_s, jsr, &out, admitted_root, NULL);
    if (result == -3) {
        *next_target = out.target;
        *next_site = out.site;
    }
    return result;
}
#endif

int sr_script_resume_next(CpuState *cpu, uint32 target, uint32 site, uint16 entry_s,
                          uint32 jsr, uint32 *next_target, uint32 *next_site) {
#if SR_SCRIPT_FAST
    return sr_script_resume_checked(cpu, target, site, entry_s, jsr, next_target, next_site, 0);
#else
    (void)next_target; (void)next_site;
    return sr_script_resume(cpu, target, site, entry_s, jsr);
#endif
}
#endif

#if SNESRECOMP_COMPACT_SHIPPING || SNESRECOMP_PROMOTED
/* A JSR (abs,X) in one call. A nonnegative result has retired the current
 * activation, just like the inline indirect caller. The two hardware
 * pushes precede the table read, which can alias the stack. */
PAIRED_TAIL_INLINE int call_indexed(CpuState *cpu, uint16 entry_stack, uint32 site,
                                    uint16 base, bool direct_first,
                                    int (*try_return)(CpuState *, uint32)) {
#if SNESRECOMP_SEMANTIC_DISPATCH_TRACE
    (void)direct_first;
#elif SNESRECOMP_TRACE || SNESRECOMP_TRACE_RECORDER
    direct_first = false;
#endif
    const uint16 top = cpu->S;
    const uint16 ret = (uint16)(site + 2u);
#if SNESRECOMP_FAST_WRAM_CALLS && SNESRECOMP_FAST_BUS > 1 && !defined(SNESRECOMP_FAST_BUS_IMPLEMENTATION) && \
    !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER
    if (top && top < 0x2000u && cpu->ram != NULL) {
        cpu->ram[top] = (uint8)(ret >> 8);
        cpu->ram[top - 1] = (uint8)ret;
        cpu->S = (uint16)(top - 2u);
    } else
#endif
    {
        cpu_write8(cpu, 0, cpu->S, (uint8)(ret >> 8));
        cpu->S = (uint16)(cpu->S - 1u);
        cpu_write8(cpu, 0, cpu->S, (uint8)ret);
        cpu->S = (uint16)(cpu->S - 1u);
    }
    cpu->host_return_valid = 1;
    CpuReturnScope owner;
    const uint32 bank = (uint32)cpu->PB << 16;
    const uint32 continuation = bank | (uint16)(site + 3u);
    const uint16 pointer = (uint16)(base + cpu->X);
#if SNESRECOMP_FAST_WRAM_CALLS && SNESRECOMP_FAST_BUS > 1 && !defined(SNESRECOMP_FAST_BUS_IMPLEMENTATION) && \
    !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && !SNESRECOMP_SEMANTIC_DISPATCH_TRACE && \
    SNESRECOMP_COMPACT_SHIPPING
    const bool defer_scope = try_return && top >= 2u && top < 0x2000u &&
                             sr_can_elide_indexed_call(cpu, pointer);
#else
    (void)try_return;
    const bool defer_scope = false;
#endif
    if (!defer_scope) cpu_return_scope_begin(&owner, cpu, continuation, entry_stack, 2u);
    const uint32 target = bank | cpu_read16_bank_wrap(cpu, cpu->PB, pointer);
    if (defer_scope) {
        /* Only a proven, balanced RTS path can commit. Declining preserves
         * both pushes and the fetched target, so neither is repeated. */
        if (try_return(cpu, target)) {
            cpu->S = top;
            return -1;
        }
        cpu_return_scope_begin(&owner, cpu, continuation, entry_stack, 2u);
    }
    const SrNativeContinuationLeaf leaf = sr_lookup_indirect_dispatch(cpu, target);
    if (leaf == NULL) {
        cpu_return_scope_end(&owner);
        cpu_trace_trapped_dispatch(cpu, target, site);
        RecompStackPop();
        return (int)cpu_trace_unresolved_goto_trap(cpu, site, target,
            "unresolved indirect JSR target", "AOT call registry");
    }
    RecompReturn result;
#if SNESRECOMP_SEMANTIC_DISPATCH_TRACE
    cpu_trace_resolved_dispatch(cpu, target, site);
#else
    if (!sr_runner_event_enabled(SR_EVENT_MASK_DYNAMIC_DISPATCH)) {
#ifdef SNESRECOMP_PTAIL_STATS
        ptail_count_stats(site, target);
#endif
        /* No callback separates lookup from entry here. The request uses
         * the live S, so it cannot have popped its own frame. A matching
         * existing owner must still receive the normal, revalidated handoff. */
        const PairedTailDriver *parent = g_sr_paired_tail_driver;
        if (direct_first && !g_tailcall_context_valid && !g_sr_paired_tail_owner &&
            (parent == NULL || parent->cpu != cpu || parent->entry_stack != cpu->S ||
             parent->activation_depth != g_recomp_stack_top)) {
            result = paired_tail_body(cpu, target, cpu->S, 1u, site, false, 1u,
                                      0, 0, leaf, 0, true);
        } else {
            result = paired_tail_resolved(cpu, target, cpu->S, 1u, site,
                                          sr_resolved_leaf_key(cpu, target), leaf);
        }
    } else
#endif
    {
        result = cpu_dispatch_paired_tail_from(cpu, target, cpu->S, 1u, site);
    }
    int exit_code = sr_call_leave(cpu, &owner, result, top);
    if (exit_code >= 0) RecompStackPop();
    return exit_code;
}

NOINLINE int sr_call_indexed(CpuState *cpu, uint16 entry_stack, uint32 site, uint16 base) {
    return call_indexed(cpu, entry_stack, site, base, false, NULL);
}
#endif

#if SNESRECOMP_COMPACT_SHIPPING
NOINLINE int sr_call_indexed_resolved(CpuState *cpu, uint16 entry_stack, uint32 site, uint16 base) {
    return call_indexed(cpu, entry_stack, site, base, true, NULL);
}

#ifdef SNESRECOMP_COMPACT_COLD_ATTRIBUTES
SNESRECOMP_COMPACT_COLD_ATTRIBUTES
#endif
NOINLINE int sr_call_indexed_guarded(CpuState *cpu, uint16 entry_stack, uint32 site, uint16 base,
                                     int (*try_return)(CpuState *, uint32)) {
    return call_indexed(cpu, entry_stack, site, base, true, try_return);
}
#endif

RecompReturn cpu_dispatch_paired_tail_from(CpuState *cpu, uint32 pc24,
        uint16 entry_stack, uint8 hrv, uint32 source_pc24) {
#ifdef SNESRECOMP_PTAIL_STATS
    ptail_count_stats(source_pc24, pc24);
#endif
    return paired_tail_plain(cpu, pc24, entry_stack, hrv, source_pc24);
}

RecompReturn cpu_dispatch_native_continuation_from(CpuState *cpu, uint32 pc24,
        uint16 entry_stack, uint8 inherited_hrv, uint32 source_pc24) {
    const uint8 live_hrv = cpu->host_return_valid;
    const uint8 live_pb = cpu->PB;
    if (inherited_hrv)
        return dispatch_paired_tail(cpu, pc24, entry_stack, inherited_hrv,
                                    source_pc24, true, live_hrv, live_pb, 0, NULL, 0);
    sr_inherit_native_continuation_context(entry_stack, inherited_hrv, live_hrv, live_pb);
    const uint64 token = sr_tailcall_context_token();
    /* Return an outward native tail before the prepared parent unwinds. A
     * looping driver here would run that target inside the stale parent. */
    const RecompReturn result = sr_dispatch_once_from(cpu, pc24, entry_stack,
                                                     source_pc24);
    sr_discard_tailcall_context(token);
    return result;
}

RecompReturn cpu_dispatch_native_continuation_leaf_from(CpuState *cpu, uint32 pc24,
        RecompReturn (*leaf)(CpuState *cpu), uint16 entry_stack, uint8 inherited_hrv,
        uint32 source_pc24) {
    if (cpu == NULL || leaf == NULL) return RECOMP_RETURN_NORMAL;
    const uint8 live_hrv = cpu->host_return_valid;
    const uint8 live_pb = cpu->PB;
    if (inherited_hrv)
        return dispatch_paired_tail(cpu, pc24, entry_stack, inherited_hrv,
                                    source_pc24, true, live_hrv, live_pb, pc24 & 0xffffffu, leaf, 0);
    sr_inherit_native_continuation_context(entry_stack, inherited_hrv, live_hrv, live_pb);
    sr_set_native_continuation_leaf(pc24, leaf);
    const uint64 token = sr_tailcall_context_token();
    const RecompReturn result = sr_dispatch_once_from(cpu, pc24, entry_stack, source_pc24);
    sr_discard_tailcall_context(token);
    return result;
}


/* Specialize one driver for ordinary, resolved and native transfers. Only
 * a synchronous indexed call can set direct_first: the caller just checked
 * ownership, supplied the live S and resolved the leaf with no observer.
 * Every deferred transfer must keep its one-shot context and owner checks. */
PAIRED_TAIL_INLINE RecompReturn paired_tail_body(CpuState *cpu, uint32 pc24,
        uint16 entry_stack, uint8 hrv, uint32 source_pc24,
        bool preserve_live_transport, uint8 live_hrv, uint8 live_pb,
        uint32 native_leaf_pc, SrNativeContinuationLeaf native_leaf,
        uint64 hle_request_serial, bool direct_first) {
    PairedTailDriver *owner = g_sr_paired_tail_driver;
    int adopted = 0;
    /* A requester whose context lies below native S has already discarded
     * its own entry frame (for example PLA, then a jump into caller code).
     * Inner drivers whose activation entry also lies below native S are dead
     * for the same reason. When S is exactly the entry of the nearest live
     * owner, no suspended inner C frame can resume by a native return: hand
     * the transfer back to that owner instead of nesting a driver around a
     * stale context. Foreign or partially popped drivers are barriers. As
     * with moved-return ownership, wrapping/non-WRAM stacks are not inferred. */
    if (!direct_first && owner != NULL && !cpu->emulation && cpu->S <= 0x1fffu &&
        entry_stack < cpu->S) {
        PairedTailDriver *live = owner;
        int skipped = 0;
        while (live != NULL && live->cpu == cpu && live->entry_stack < cpu->S) {
            live = live->previous;
            ++skipped;
        }
        if (live != NULL && live->cpu == cpu && cpu->S == live->entry_stack &&
            live->activation_depth <= g_recomp_stack_top) {
            owner = live;
            entry_stack = live->entry_stack;
            hrv = live->hrv;
            adopted = 1;
            if (skipped != 0) {
                g_sr_paired_tail_owner = live;
            }
        }
    }
    if (hle_request_serial != 0)
        sr_reinstall_hle_tail_context(hle_request_serial, entry_stack, hrv,
                                      preserve_live_transport, false, live_hrv, live_pb);
    else if (preserve_live_transport)
        sr_inherit_native_continuation_context(entry_stack, hrv, live_hrv, live_pb);
    else
        sr_tail_inherit_return_context(entry_stack, hrv);
    if (!direct_first && native_leaf != NULL && g_tailcall_context_valid) {
        g_tailcall_context.native_leaf_pc = native_leaf_pc;
        g_tailcall_context.native_leaf = native_leaf;
    }
    const uint64 token = sr_tail_context_token();
    if (!direct_first && owner != NULL && owner->cpu == cpu && owner->entry_stack == entry_stack &&
        (adopted || owner->activation_depth == g_recomp_stack_top)) {
        SR_CALL_STAT(SR_STAT_PAIRED_HANDED_UP);
        sr_tail_request(pc24, entry_stack, source_pc24);
        return RECOMP_RETURN_TAILCALL;
    }
    SR_CALL_STAT(SR_STAT_PAIRED_DRIVER);
    PairedTailDriver driver = {g_sr_paired_tail_driver, cpu, entry_stack, hrv,
                               g_recomp_stack_top};
    g_sr_paired_tail_driver = &driver;
#if SNESRECOMP_COMPACT_SHIPPING
    RecompReturn result = direct_first
        ? sr_dispatch_indexed_first(cpu, pc24, source_pc24, native_leaf)
        : cpu_dispatch_pc_from(cpu, pc24, entry_stack, source_pc24);
#else
    RecompReturn result = cpu_dispatch_pc_from(cpu, pc24, entry_stack, source_pc24);
#endif
    while (result == RECOMP_RETURN_TAILCALL && g_sr_paired_tail_owner == &driver) {
        /* A deeper transfer adopted this driver through dead inner drivers. */
        g_sr_paired_tail_owner = NULL;
        result = cpu_dispatch_pc_from(cpu, g_tailcall_pc24, g_tailcall_miss_s,
                                      g_tailcall_src24);
    }
    g_sr_paired_tail_driver = driver.previous;
    /* A missing body or an HLE without a generated prologue must not leak
     * this one-shot context into an unrelated later function. An adopted
     * transfer still unwinding outward keeps its context for the owner. */
    if (preserve_live_transport)
        sr_discard_tailcall_context(token);
    else if (result != RECOMP_RETURN_TAILCALL || g_sr_paired_tail_owner == NULL)
        sr_tail_drop_context();
    return result;
}

static RecompReturn dispatch_paired_tail(CpuState *cpu, uint32 pc24,
        uint16 entry_stack, uint8 hrv, uint32 source_pc24,
        bool preserve_live_transport, uint8 live_hrv, uint8 live_pb,
        uint32 native_leaf_pc, SrNativeContinuationLeaf native_leaf,
        uint64 hle_request_serial) {
    return paired_tail_body(cpu, pc24, entry_stack, hrv, source_pc24,
                            preserve_live_transport, live_hrv, live_pb, native_leaf_pc,
                            native_leaf, hle_request_serial, false);
}

SNESRECOMP_HOT_CODE(paired_tail_plain)
static NOINLINE RecompReturn paired_tail_plain(CpuState *cpu, uint32 pc24,
        uint16 entry_stack, uint8 hrv, uint32 source_pc24) {
    return paired_tail_body(cpu, pc24, entry_stack, hrv, source_pc24, false, hrv, 0, 0, NULL, 0, false);
}


/* Like the plain transfer, a resolved indirect jump only carries ownership.
 * Compile it separately from native/HLE continuations so it needn't set up
 * live transport or a physical completion context. */
SNESRECOMP_HOT_DISPATCH(paired_tail_resolved)
static NOINLINE RecompReturn paired_tail_resolved(CpuState *cpu, uint32 pc24,
        uint16 entry_stack, uint8 hrv, uint32 source_pc24,
        uint32 leaf_key, SrNativeContinuationLeaf leaf) {
    return paired_tail_body(cpu, pc24, entry_stack, hrv, source_pc24,
                            false, hrv, 0, leaf_key, leaf, 0, false);
}
