#ifndef SNESRECOMP_PAIRED_TAIL_INTERNAL_H
#define SNESRECOMP_PAIRED_TAIL_INTERNAL_H

#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/runtime_constants.h"
#include "snesrecomp/runtime_config.h"
#include <stddef.h>

/* The guest block that started last, whatever history the build keeps. */
#if !SNESRECOMP_TRACE && SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST
extern uint32 g_sr_current_guest_block;
static inline uint32 sr_last_guest_block(void) { return g_sr_current_guest_block; }
#else
extern uint32 g_sr_block_ring[kRuntimeBlockTraceRingCapacity];
extern unsigned g_sr_block_index;
static inline uint32 sr_last_guest_block(void) {
    return g_sr_block_ring[(g_sr_block_index - 1u) & kRuntimeBlockTraceRingMask] & 0xffffffu;
}
#endif

/* Transient execution tracking; not part of a saved machine state. */
typedef struct PairedTailDriver PairedTailDriver;
struct PairedTailDriver {
    PairedTailDriver *previous;
    CpuState *cpu;
    uint16 entry_stack;
    uint8 hrv;
    int activation_depth;
};
/* Captured ownership and live transport are independent. This value is
 * transient, borrowed execution state; it is never part of a CPU save. */
typedef RecompReturn (*SrNativeContinuationLeaf)(CpuState *cpu);
typedef struct SrTailcallEntryContext {
    uint16 entry_stack;
    uint8 inherited_hrv;
    uint8 live_hrv;
    uint8 live_pb;
    bool preserve_live_transport;
    bool transport_applied;
    /* Complete the physical leaf before any caller/driver adoption. */
    bool physical_footer;
    /* First-body override. Registry results also carry the M/X used to select them. */
    uint32 native_leaf_pc;
    SrNativeContinuationLeaf native_leaf;
} SrTailcallEntryContext;
extern PairedTailDriver *g_sr_paired_tail_driver;
/* Owner token while an adopted transfer unwinds through dead inner drivers.
 * Dispatch loops propagate the pending request; only this driver consumes it.
 * Cleared together with the other transient execution state on abandonment. */
extern PairedTailDriver *g_sr_paired_tail_owner;
/* Only the generated wrapper that issued an HLE branch may drive it locally.
 * An escaped child's tail must retain its nonlocal-return meaning. Also hands
 * back the serial the request's own install took (request_serial may be NULL). */
int sr_take_hle_tail_request(int activation_depth, SrTailcallEntryContext *context,
                             uint64 *request_serial);
void sr_inherit_native_continuation_context(uint16 entry_stack, uint8 inherited_hrv,
                                           uint8 live_hrv, uint8 live_pb);
void sr_inherit_physical_footer_context(uint16 entry_stack, uint8 inherited_hrv,
                                       uint8 live_hrv, uint8 live_pb);
/* Rewrite an HLE request's install for its paired driver or physical footer
 * without minting a new serial, but only while the slot still holds the
 * request_serial that install took; otherwise install afresh. The request path
 * never snapshots that serial, so one logical transfer keeps one token, as the
 * generated paired tail does (and the native RTS, which installs none). */
void sr_reinstall_hle_tail_context(uint64 request_serial, uint16 entry_stack,
        uint8 inherited_hrv, bool preserve_live_transport, bool physical_footer,
        uint8 live_hrv, uint8 live_pb);
/* Registry selection uses the authored continuation address. Its entry probes
 * and body retain the live bank/hint that the unsplit body would have seen.
 * Applying transport does not consume inherited ownership metadata. */
void sr_apply_native_continuation_transport(CpuState *cpu);
/* Install/consume only the first exact authored target. An unrelated or mirrored
 * first target clears the selector and retains ordinary registry lookup. */
void sr_set_native_continuation_leaf(uint32 pc24, SrNativeContinuationLeaf leaf);
SrNativeContinuationLeaf sr_take_native_continuation_leaf(uint32 pc24);
SrNativeContinuationLeaf sr_take_dispatch_leaf(CpuState *cpu, uint32 pc24);
SrNativeContinuationLeaf sr_lookup_indirect_dispatch(CpuState *cpu, uint32 pc24);
#if SNESRECOMP_COMPACT_SHIPPING
/* Post-push, before the indexed table read. Only a pure, balanced child can
 * run without the ordinary dispatcher and scope. */
bool sr_can_elide_indexed_call(CpuState *cpu, uint16 pointer);
/* Synchronous only. An unobserved indexed call has just resolved the live
 * target, installed ownership and acquired a fresh paired driver. */
RecompReturn sr_dispatch_indexed_first(CpuState *cpu, uint32 target, uint32 site,
                                       SrNativeContinuationLeaf leaf);
#endif
uint64 sr_tailcall_context_token(void);
void sr_discard_tailcall_context(uint64 token);
/* Dispatch one body, propagating its outward transfer before a prepared
 * parent unwinds. Uses the same registry/miss/PB/width logic as the driver. */
RecompReturn sr_dispatch_once_from(CpuState *cpu, uint32 pc24,
                                  uint16 miss_stack, uint32 source_pc24);

#if SR_SCRIPT_FAST
/* Wide mode is a precondition on BOTH sides of the opaque call. The
 * actual registry always supplies the callable. No cached code pointer,
 * low-word alias or native override can authorize a generated rejoin. */
static inline SrNativeContinuationLeaf sr_script_route(const SrScriptRoutes *routes,
                                                       uint32 pc, uint32 *ordinal,
                                                       const SrScriptBinding **binding) {
    if (!routes) return NULL;
    const SrScriptRoute *r = &routes->slots[((uint32)(uint16)pc * routes->multiplier) >> routes->shift];
    const uint32 index = routes->binding_count ? r->row & 0xffffffu : r->row;
    if (pc != (r->tag & 0xffffffu) || index >= g_dispatch_table_count) return NULL;
    const DispatchEntry *entry = &g_dispatch_table[index];
    if (entry->pc24 != pc) return NULL;
    const SrCallee callee = sr_dispatch_variant(entry, 0);
    if (!callee) return NULL;
    const unsigned id = r->row >> 24;
    if (binding && !(r->tag >> 24) && id && id <= routes->binding_count && routes->bindings) {
        const SrScriptBinding *b = &routes->bindings[id - 1];
        if (b->entry == callee && b->ready && b->body && b->declined)
            *binding = b;
    }
    if (ordinal) *ordinal = r->tag >> 24;
    return callee;
}
#endif

/* The one-shot context slot itself, and the bodies of its smallest operations.
 * A transfer between two generated functions installs a context, makes a
 * request, takes a token and has the dispatcher consult the slot twice, in
 * three source files; as calls those cost more than the transfer does. The
 * functions of the same purpose declared above and in generated_support.h are
 * these bodies, and remain the interface for everything outside the runtime's
 * own call, return and dispatch paths. */
extern SrTailcallEntryContext g_tailcall_context;
extern uint64 g_tailcall_context_serial;
extern uint64 g_tailcall_generated_serials;
extern bool g_tailcall_context_valid;
extern int g_hle_tail_request_depth;
extern uint64 g_hle_tail_request_serial;
extern uint32_t g_tailcall_pc24;
extern uint16_t g_tailcall_miss_s;
extern uint32_t g_tailcall_src24;

/* The first eight bytes of a plain context are two words on common
 * little-endian targets. Check the layout explicitly. Constant-size copies
 * avoid aliasing the context through a pointer of the wrong type. */
static inline bool sr_plain_tail_header(const SrTailcallEntryContext *ctx, uint16 stack, uint8 hrv) {
#if defined(__GNUC__) && defined(__BYTE_ORDER__) && __BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__
    if (sizeof(bool) == 1 && sizeof(uint32) == 4 &&
        offsetof(SrTailcallEntryContext, inherited_hrv) == 2 &&
        offsetof(SrTailcallEntryContext, live_hrv) == 3 &&
        offsetof(SrTailcallEntryContext, live_pb) == 4 &&
        offsetof(SrTailcallEntryContext, preserve_live_transport) == 5 &&
        offsetof(SrTailcallEntryContext, transport_applied) == 6 &&
        offsetof(SrTailcallEntryContext, physical_footer) == 7) {
        uint32 ownership, transport;
        __builtin_memcpy(&ownership, ctx, sizeof ownership);
        __builtin_memcpy(&transport, (const unsigned char *)ctx + 4, sizeof transport);
        return ownership == (stack | ((uint32)hrv * 0x01010000u)) && !transport;
    }
#endif
    return ctx->entry_stack == stack && ctx->inherited_hrv == hrv && ctx->live_hrv == hrv &&
           !ctx->live_pb && !ctx->preserve_live_transport && !ctx->transport_applied &&
           !ctx->physical_footer;
}

/* A generated HLE wrapper has retired. Only its own plain request to the
 * current paired owner can skip context reinstallation. A replacement with
 * identical field values is still a different request. The caller decides
 * whether active observers allow consuming or forwarding this transfer. */
static inline bool sr_plain_hle_handoff(const CpuState *cpu, uint16 stack, uint8 hrv) {
    const PairedTailDriver *owner = g_sr_paired_tail_driver;
    return hrv && cpu && cpu->S == stack && owner && owner->cpu == cpu &&
           owner->entry_stack == stack && owner->activation_depth == g_recomp_stack_top &&
           owner->hrv == hrv && !g_sr_paired_tail_owner && !g_cpu_owned_unwind_scope &&
           g_hle_tail_request_depth > 0 && g_hle_tail_request_depth == g_recomp_stack_top + 1 &&
           g_tailcall_context_valid && g_hle_tail_request_serial &&
           g_hle_tail_request_serial == g_tailcall_context_serial &&
           sr_plain_tail_header(&g_tailcall_context, stack, hrv) && !g_tailcall_context.native_leaf &&
           !g_tailcall_context.native_leaf_pc;
}

static inline uint64 sr_next_tail_serial(void) {
    if (!++g_tailcall_generated_serials) ++g_tailcall_generated_serials;
    return g_tailcall_generated_serials;
}

/* cpu_tailcall_inherit_return_context: ownership only, no live transport. */
static inline void sr_tail_inherit_return_context(uint16 entry_stack, uint8 hrv) {
    /* Assign the complete context without clearing and rewriting its
     * prefix on every transfer. Keep in sync with SrTailcallEntryContext. */
    g_tailcall_context.entry_stack = entry_stack;
    g_tailcall_context.inherited_hrv = hrv;
    g_tailcall_context.live_hrv = hrv;
    g_tailcall_context.live_pb = 0;
    g_tailcall_context.preserve_live_transport = false;
    g_tailcall_context.transport_applied = false;
    g_tailcall_context.physical_footer = false;
    g_tailcall_context.native_leaf_pc = 0;
    g_tailcall_context.native_leaf = NULL;
    g_tailcall_context_serial = sr_next_tail_serial();
    g_tailcall_context_valid = true;
}

/* cpu_tailcall_request */
static inline void sr_tail_request(uint32 pc24, uint16 miss_stack, uint32 source_pc24) {
    g_hle_tail_request_depth = 0;
    g_tailcall_pc24 = pc24 & 0xffffffu;
    g_tailcall_miss_s = miss_stack;
    g_tailcall_src24 = source_pc24 & 0xffffffu;
}

/* sr_tailcall_context_token */
static inline uint64 sr_tail_context_token(void) {
    return g_tailcall_context_valid ? g_tailcall_context_serial : 0;
}

/* sr_apply_native_continuation_transport, for a CPU known to exist. */
static inline void sr_tail_apply_transport(CpuState *cpu) {
    if (g_tailcall_context_valid && g_tailcall_context.preserve_live_transport &&
        !g_tailcall_context.transport_applied) {
        cpu->PB = g_tailcall_context.live_pb;
        cpu->host_return_valid = g_tailcall_context.live_hrv;
        g_tailcall_context.transport_applied = true;
    }
}

/* A native override is keyed only by its address. A resolved registry body
 * is valid for that address and those live widths, and can be discarded. */
enum { kResolvedLeafKey = 1u << 26 };
static inline uint32 sr_resolved_leaf_key(const CpuState *cpu, uint32 pc24) {
    return (pc24 & 0xffffffu) | kResolvedLeafKey |
           ((uint32)(cpu->m_flag & 1u) << 24) | ((uint32)(cpu->x_flag & 1u) << 25);
}

/* sr_take_native_continuation_leaf */
static inline SrNativeContinuationLeaf sr_tail_take_leaf(uint32 pc24) {
    if (!g_tailcall_context_valid || g_tailcall_context.native_leaf == NULL) return NULL;
    const SrNativeContinuationLeaf leaf =
        (pc24 & 0xffffffu) == g_tailcall_context.native_leaf_pc
            ? g_tailcall_context.native_leaf : NULL;
    /* Taking the first dispatch clears only selection. The real prologue still
     * consumes independent ownership and retains entry-observer live edits. */
    g_tailcall_context.native_leaf = NULL;
    g_tailcall_context.native_leaf_pc = 0;
    return leaf;
}

/* cpu_take_tailcall_return_context with nothing to hand back: drop the slot. */
static inline void sr_tail_drop_context(void) {
    if (!g_tailcall_context_valid) return;
    g_tailcall_context_valid = false;
    g_hle_tail_request_depth = 0;
}

#endif
