/* Entry, exit and recovery for promoted bodies. See game/promoted.h.
 * Included by call_boundary.c, which owns the call envelope this rebuilds and
 * which every port already compiles with its hot runtime settings. */
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/promoted.h"
#include "promoted_internal.h"
#include "promoted_pointer_internal.h"
#include "paired_tail_internal.h"
#include "runner_internal.h"
#include "runner_state_internal.h"
#include "snes/dma.h"
#include "snes/snes.h"

#include <string.h>

/* Promoted code reports neither blocks nor loops nor its accesses to low RAM.
 * A build that records or counts those runs the ordinary bodies. Observers
 * that subscribe while the program runs are looked for at every entry. */
#define SR_PROMOTED_ENABLED (!SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && \
    !SNESRECOMP_SEMANTIC_DISPATCH_TRACE && !SNESRECOMP_REVERSE_DEBUG && !SNESRECOMP_WATCHDOG)

extern uint16_t g_cpu_entry_s[];
extern uint8_t g_cpu_entry_hrv[];

typedef struct StoppedCall {
    const SrPromotedSite *site;
    int reason; /* why the innermost callee stopped, as it returned it */
    uint16 stack; /* S at the call, before the return address */
} StoppedCall;

/* Filled innermost first while a stopped chain returns. Every entry is read
 * before any ordinary code runs, so a later stop can reuse the array. */
static StoppedCall g_stopped[kPromotedHeight];
static int g_stopped_count;
#if SR_PROMOTED_ENABLED
/* The routine a body jumped to when it returns kJumped. */
enum { kJumped = 2 };
static const SrPromoted *g_jumped_to;
/* One past the record whose callee is being entered, or zero. */
static int g_replay;
static uint16 g_replay_stack;
#endif


int sr_promoted_disabled;

/* Registers sit below $8000 in the banks without bit 6. Nearly every address
 * a body passes here is ROM or the rest of work RAM, so one or two tests do. */
#define SR_REGISTER_SPACE(address) SR_PROMOTED_UNLIKELY(!((address) & 0x8000u) && !((address) & 0x400000u))

SNESRECOMP_HOT_CODE(sr_promoted_read8)
uint32 sr_promoted_read8(CpuState *cpu, uint32 address) {
    if (SR_REGISTER_SPACE(address) && sr_host_read(address & 0xffffu)) return SR_PROMOTED_HOST;
    return cpu_read8(cpu, (uint8)(address >> 16), (uint16)address);
}
SNESRECOMP_HOT_CODE(sr_promoted_read16)
uint32 sr_promoted_read16(CpuState *cpu, uint32 address) {
    if (SR_REGISTER_SPACE(address) && (sr_host_read(address & 0xffffu) || sr_host_read((address & 0xffffu) + 1u)))
        return SR_PROMOTED_HOST;
    return cpu_read16(cpu, (uint8)(address >> 16), (uint16)address);
}
/* DMA runs inside the write that starts it. It gets to a callback by way of a
 * sound port on the B bus, or of any register if its A bus side is in the part
 * of a bank that has them. Both tests are generous. */
bool sr_promoted_dma_hosts(uint32 channels) {
    for (unsigned i = 0; i < kDmaChannelCount; i++) {
        const DmaChannel *const c = &g_snes->dma->channel[i];
        if (!(channels >> i & 1u)) continue;
        if ((uint8)(c->bAdr - ((SR_HOST_PORTS & 0xffu) - 3u)) < SR_HOST_PORT_COUNT + 3u) return true;
        if (c->aBank & 0x40u) continue;
        const uint32 more = c->fixed ? 0u : (c->size - 1u) & 0xffffu;
        if (c->decrement && more > c->aAdr) return true; /* through zero to the top of the bank */
        const uint32 first = c->decrement ? c->aAdr - more : c->aAdr, last = first + more;
        if (!(last < 0x2000u || (first >= 0x8000u && last < 0x10000u))) return true;
    }
    return false;
}

static inline bool write_hosts(uint32 reg, uint32 value) {
    return sr_host_write(reg) || (reg == SR_HOST_MDMAEN && sr_promoted_dma_hosts(value));
}

SNESRECOMP_HOT_CODE(sr_promoted_write8)
uint32 sr_promoted_write8(CpuState *cpu, uint32 address, uint32 value) {
    if (SR_REGISTER_SPACE(address) && write_hosts(address & 0xffffu, value)) return 1u;
    cpu_write8(cpu, (uint8)(address >> 16), (uint16)address, (uint8)value);
    return 0;
}
SNESRECOMP_HOT_CODE(sr_promoted_write16)
uint32 sr_promoted_write16(CpuState *cpu, uint32 address, uint32 value) {
    if (SR_REGISTER_SPACE(address) &&
        (write_hosts(address & 0xffffu, value) || write_hosts((address & 0xffffu) + 1u, value >> 8)))
        return 1u;
    cpu_write16(cpu, (uint8)(address >> 16), (uint16)address, (uint16)value);
    return 0;
}

uint32 sr_promoted_hosts(uint32 address, unsigned width) {
    /* Pointers are at most three bytes. Even one starting at $ffff
     * reaches only $0001 across the bank boundary, below any register. */
    if (width <= 3u && (!SR_REGISTER_SPACE(address) || (address & 0xffffu) < 0x1ffeu)) return 0u;
    for (unsigned i = 0; i < width; i++) {
        const uint32 at = address + i, reg = at & 0xffffu;
        if (SR_REGISTER_SPACE(at) && (sr_host_read(reg) || sr_host_write(reg) || reg == SR_HOST_MDMAEN)) return 1u;
    }
    return 0;
}

/* Whether a run of count bytes from start, in steps of delta, has the register. */
static bool run_has(uint32 start, uint32 count, int delta, uint32 reg) {
    return ((delta > 0 ? reg - start : start - reg) & 0xffffu) < count;
}

uint32 sr_promoted_move(CpuState *cpu, uint32 banks, uint32 x, uint32 y,
                        uint32 count, int delta) {
    const uint8 from = (uint8)(banks >> 8), to = (uint8)banks;
    if (!(from & 0x40u) && run_has(x, count, delta, SR_HOST_RDNMI)) return 1u;
    if (!(to & 0x40u) && (run_has(y, count, delta, SR_HOST_INIDISP) || run_has(y, count, delta, SR_HOST_MDMAEN))) return 1u;
    for (uint32 port = 0; port < SR_HOST_PORT_COUNT; port++)
        if (!(to & 0x40u) && run_has(y, count, delta, SR_HOST_PORTS + port)) return 1u;
    while (count--) {
        cpu_write8(cpu, to, (uint16)y, cpu_read8(cpu, from, (uint16)x));
        x = (x + (uint32)delta) & 0xffffu;
        y = (y + (uint32)delta) & 0xffffu;
    }
    return 0;
}

uint32 sr_promoted_decimal(uint32 lhs, uint32 rhs, uint32 carry, unsigned kind) {
    const unsigned bits = kind & 1u ? 16u : 8u;
    const uint32 sign = 1u << (bits - 1u);
    uint32 out = 0, digit_carry = carry;
    if (kind & 2u) {
        const uint32 total = lhs - rhs - (1u - carry);
        uint32 borrow = 1u - carry;
        for (unsigned shift = 0; shift < bits; shift += 4u) {
            uint32 n = (lhs >> shift & 15u) - (rhs >> shift & 15u) - borrow;
            borrow = n >> 31;
            if (borrow) n += 10u;
            out |= (n & 15u) << shift;
        }
        return out | (total >> bits & 1u ? 0u : 1u << 16) |
               (((lhs ^ rhs) & (lhs ^ total) & sign) != 0) << 17;
    }
    uint32 into_top = 0;
    for (unsigned shift = 0; shift < bits; shift += 4u) {
        into_top = digit_carry;
        uint32 n = (lhs >> shift & 15u) + (rhs >> shift & 15u) + digit_carry;
        digit_carry = n > 9u;
        if (digit_carry) n += 6u;
        out |= (n & 15u) << shift;
    }
    /* The overflow looks at the top digits before they are adjusted. */
    const unsigned top = bits - 4u;
    const uint32 sum = (lhs & 15u << top) + (rhs & 15u << top) + (into_top << top);
    return out | digit_carry << 16 | (((lhs ^ sum) & (rhs ^ sum) & sign) != 0) << 17;
}

void sr_promoted_pull_status(CpuState *cpu, uint32 status) {
    cpu->P = (uint8)status;
    cpu_p_to_mirrors(cpu);
}

/* One activation and the bodies that run in it. The C frame that made it keeps
 * what an ordinary body would in its entry locals. The activation stack cannot
 * give that back after a wait: where a port suspends the game by its own means,
 * the next tick clears the stack, and its interrupt handlers fill it again. */
typedef struct Running {
    const SrPromoted *last; /* the body that ran last */
    uint16 stack;           /* S and PB as it found them */
    uint8 pb;
    bool driving;
    PairedTailDriver driver;
} Running;
/* Nested calls need only the entry S and paired-caller bit. Keep the
 * previous word in the C activation, independent of the guest depth.
 * A wait may clear or reuse the guest stack while this body is suspended. */
static SNESRECOMP_HOT_DISPATCH_BSS uint32 g_owner_context;

static inline uint32 own_context(void) { return g_owner_context; }
uint32 sr_promoted_context(void) { return own_context(); }

int sr_promoted_abandon(int result) {
    RecompStackPop();
    return -1 - result;
}

int sr_promoted_interrupt(CpuState *cpu) {
    cpu->S = (uint16)(cpu->S + 1u);
    cpu->P = cpu_read8(cpu, 0u, cpu->S);
    cpu_p_to_mirrors(cpu);
    cpu->S = (uint16)(cpu->S + (cpu->emulation ? 2u : 3u));
    RecompStackPop();
    return -1;
}

int sr_promoted_return(CpuState *cpu, uint32 source, unsigned flags) {
    /* Most of these pulled what their dispatcher had pushed and are plain
     * returns now. */
    const uint32 context = own_context();
    return -1 - (int)(flags & SR_RETURN_LONG ? sr_return_plain_long(cpu, context, source, NULL)
                                             : sr_return_plain(cpu, context, source, NULL));
}

int sr_promoted_tail(CpuState *cpu, uint32 address) {
    /* The registry may name a mirror. The live bank stays. */
    return -1 - (int)sr_tail_transfer(cpu, own_context(), 0x1000000u | address,
                                      (uint32)cpu->PB << 16 | address);
}

int sr_promoted_far(CpuState *cpu, RecompReturn (*target)(CpuState *cpu), uint32 address) {
    cpu->PB = (uint8)(address >> 16);
    return -1 - (int)sr_tail_transfer_to(cpu, own_context(), address, target);
}

NOINLINE RecompReturn sr_promoted_missing(CpuState *cpu, uint32 pc) {
    RecompStackPop();
    return sr_missing_mx_variant_warn(cpu, (uint32)cpu->PB << 16 | (pc & 0xffffu), cpu->m_flag, cpu->x_flag, NULL);
}

uint32 sr_promoted_pointer(CpuState *cpu, uint32 bank, uint32 address) {
    return sr_promoted_pointer_word(cpu, bank, address);
}

SNESRECOMP_HOT_CODE(sr_promoted_exit_nz)
int sr_promoted_exit_nz(CpuState *cpu, uint32 nv, uint32 zv) {
    cpu->_flag_N = (uint8)(nv >> 31);
    cpu->_flag_Z = zv == 0;
    return 0;
}
SNESRECOMP_HOT_CODE(sr_promoted_exit_nzc)
int sr_promoted_exit_nzc(CpuState *cpu, uint32 nv, uint32 zv, uint32 c) {
    cpu->_flag_N = (uint8)(nv >> 31);
    cpu->_flag_Z = zv == 0;
    cpu->_flag_C = (uint8)c;
    return 0;
}
SNESRECOMP_HOT_CODE(sr_promoted_exit_nzcv)
int sr_promoted_exit_nzcv(CpuState *cpu, uint32 nv, uint32 zv, uint32 cv) {
    cpu->_flag_N = (uint8)(nv >> 31);
    cpu->_flag_Z = zv == 0;
    cpu->_flag_C = (uint8)(cv & 1u);
    cpu->_flag_V = (uint8)(cv >> 15);
    return 0;
}

/* What a body was compiled to rely on, for an entry or behind a call. */
CALL_INLINE bool bases_hold(const CpuState *cpu, uint32 flags, uint32 pb, uint32 db, uint32 page) {
    if ((flags & SR_PROMOTED_NEEDS_PB) && cpu->PB != pb) return false;
    if ((flags & SR_PROMOTED_EXACT_BANK) && cpu->DB != db) return false;
    if ((flags & SR_PROMOTED_EXACT_PAGE) && cpu->D != page) return false;
    if ((flags & SR_PROMOTED_NEEDS_BANK) && !sr_promoted_low_bank(cpu->DB)) return false;
    return !(flags & SR_PROMOTED_NEEDS_PAGE) || sr_promoted_low_page(cpu->D);
}

/* Promoted code writes low RAM, starts blocks and follows computed transfers
 * without a word to anyone. Whoever subscribed to one of these, or asked for a
 * checkpoint in front of every block, gets the ordinary bodies. */
static inline bool observed(void) {
    enum {
        kEvents = SR_EVENT_MASK_MEMORY_WRITE | SR_EVENT_MASK_REGISTER_ACCESS | SR_EVENT_MASK_DYNAMIC_DISPATCH
#if SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_FULL
            | SR_EVENT_MASK_EXECUTION_BLOCK
#endif
    };
#if SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_FULL
    if (sr_has_execution_checkpoint()) return true;
#endif
    return sr_runner_event_enabled(kEvents);
}

/* Zero, or the number of the first condition that fails behind a call. */
static inline int mismatch(const CpuState *cpu, const uint8 *sp, const SrPromotedCall *call) {
    const uint32 expect = call->expect;
    if (cpu->S != (uint16)(sp - cpu->ram + (expect & SR_PROMOTED_BANKED ? 1 : 0))) return 11;
    if (cpu->_flag_D | cpu->emulation) return 12;
    if (!(expect & SR_PROMOTED_ANY_WIDTHS) && ((uint32)cpu->m_flag << 1 | cpu->x_flag) != (expect & 3u)) return 13;
    if (cpu->x_flag && (cpu->X | cpu->Y) > 0xffu) return 14;
    if (!bases_hold(cpu, expect, expect >> 8 & 0xffu, expect >> 16 & 0xffu, call->page)) return 15;
    return observed() ? 16 : 0;
}

SNESRECOMP_HOT_CODE(sr_promoted_check)
int sr_promoted_check(CpuState *cpu, const uint8 *sp, const SrPromotedCall *call) {
    const int failed = mismatch(cpu, sp, call);
    if (SR_PROMOTED_UNLIKELY(failed)) {
        sr_promoted_cause(sr_last_guest_block(), -failed);
        return SR_PROMOTED_AT(call->resume, call->expect & SR_PROMOTED_SELECTS
            ? (unsigned)cpu->m_flag << 1 | cpu->x_flag : call->expect & 3u, call->expect >> 24 & 7u);
    }
    return 0;
}

SNESRECOMP_HOT_CODE(sr_promoted_call_row)
int sr_promoted_call_row(CpuState *cpu, uint8 *sp, const SrPromotedCall *call) {
    cpu->S = (uint16)(sp - cpu->ram);
    const int left = sr_call_row(cpu, (uint16)own_context(), NULL, (const SrRowCallSite *)call->site);
    return left >= 0 ? sr_promoted_abandon(left) : sr_promoted_check(cpu, sp, call);
}

SNESRECOMP_HOT_CODE(sr_promoted_call_site)
int sr_promoted_call_site(CpuState *cpu, uint8 *sp, const SrPromotedCall *call) {
    cpu->S = (uint16)(sp - cpu->ram);
    const int left = sr_call_site(cpu, (uint16)own_context(), NULL, (const SrCallSite *)call->site);
    return left >= 0 ? sr_promoted_abandon(left) : sr_promoted_check(cpu, sp, call);
}

NOINLINE int sr_promoted_unwind(CpuState *cpu, const SrPromotedSite *site, int reason, uint8 *sp) {
    if (reason != 1) g_stopped_count = 0;
    /* The planner bounds every chain below this capacity. */
    if (g_stopped_count < kPromotedHeight) {
        StoppedCall *call = &g_stopped[g_stopped_count++];
        call->site = site;
        call->reason = reason;
        call->stack = (uint16)(sp - cpu->ram);
    }
    return 1;
}

#if SR_PROMOTED_ENABLED
/* Zero, or the number of the first condition that fails. */
CALL_INLINE int refusal(const CpuState *cpu, const SrPromoted *entry) {
    const uint32 flags = entry->pc_flags >> 24, s = cpu->S;
    if (((uint32)cpu->m_flag << 1 | cpu->x_flag) != (flags & 3u)) return 1;
    if (cpu->emulation | cpu->_flag_D | ((uintptr_t)cpu->ram & 1u)) return 2;
    if (s < (uint32)entry->below << 2 || s + entry->above >= 0x2000u) return 3;
    if ((flags & SR_PROMOTED_X) && (cpu->X | cpu->Y) > 0xffu) return 4;
    if (!bases_hold(cpu, flags, entry->returns_bank >> 16 & 0xffu, entry->returns_bank >> 24, entry->page)) return 5;
    return observed() ? 6 : 0;
}

/* The return in the bank that owns the code, as ordinary bodies name it. */
CALL_INLINE uint32 return_pc(const SrPromoted *entry) {
    return (entry->pc_flags & 0xff0000u) | (entry->returns_bank & 0xffffu);
}

static RecompReturn finish(CpuState *cpu, uint32 context, const SrPromoted *entry) {
    const uint32 source = return_pc(entry);
    return (entry->pc_flags >> 24) & SR_PROMOTED_LONG
        ? sr_return_plain_long(cpu, context, source, NULL)
        : sr_return_plain(cpu, context, source, NULL);
}

/* The ordinary entry of a promoted routine, for continuing it there. */
static NOINLINE SrCallee ordinary_entry(const SrPromoted *entry) {
    const uint32 pc = entry->pc_flags & 0xffffffu;
    unsigned low = 0, high = g_dispatch_table_count;
    while (low < high) {
        const unsigned middle = (low + high) / 2u;
        if (g_dispatch_table[middle].pc24 < pc) low = middle + 1u;
        else high = middle;
    }
    return low < g_dispatch_table_count && g_dispatch_table[low].pc24 == pc
        ? sr_dispatch_variant(&g_dispatch_table[low], (entry->pc_flags >> 24) & 3u) : NULL;
}

/* A routine stopped. Arrange for its ordinary entry, called next, to rebuild
 * the skipped calls below it and continue where the innermost one stopped.
 * pb is the bank the routine was entered in. */
static void plan_replay(CpuState *cpu, int result, uint8 pb) {
    SR_PROMOTED_STAT(stopped);
    g_replay_stack = cpu->S;
    if (result == 1) {
        SR_PROMOTED_STAT(chains);
        cpu->PB = pb;
        g_replay = g_stopped_count + 1;
    } else {
        g_stopped[0].reason = result;
        g_replay = 1;
    }
}

/* Enter one recorded callee through its ordinary wrapper, which pushes the
 * activation the promoted call skipped. The return address is already on the
 * guest stack and may have been replaced, so it is not written again. */
static int replay_call(CpuState *cpu, int index, uint16 entry_stack) {
    const StoppedCall call = g_stopped[index];
    const int is_long = (call.site->pc_flags & SR_CALL_SITE_LONG) != 0;
    const uint8 bytes = (uint8)(2 + is_long), pb = cpu->PB;
    CpuReturnScope scope;
    cpu->S = (uint16)(call.stack - bytes);
    cpu->host_return_valid = 1;
    cpu_return_scope_begin(&scope, cpu, (uint32)pb << 16 | (uint16)(call.site->pc_flags + bytes + 1u),
                           entry_stack, bytes);
    if (is_long) cpu->PB = (uint8)(call.site->pc_flags >> 16);
    g_replay = index + 1;
    const RecompReturn result = call.site->callee(cpu);
    return is_long ? sr_call_leave_long(cpu, &scope, result, call.stack, pb)
                   : sr_call_leave(cpu, &scope, result, call.stack);
}

/* Returns a block of this routine, or a finished result. */
static int replay_below(CpuState *cpu, uint32 context, int index) {
    const SrPromotedSite *const site = g_stopped[index].site;
    if (site->pc_flags & SR_PROMOTED_SITE_TAIL) {
        /* The target stopped in this routine's place. */
        if (site->pc_flags & SR_CALL_SITE_LONG) cpu->PB = (uint8)(site->pc_flags >> 16);
        cpu->host_return_valid = (uint8)(context >> 16);
        cpu_tailcall_inherit_return_context((uint16)context, (uint8)(context >> 16));
        g_replay = index + 1;
        const RecompReturn result = site->callee(cpu);
        RecompStackPop();
        return -1 - (int)result;
    }
    const int left = replay_call(cpu, index, (uint16)context);
    if (left >= 0) {
        RecompStackPop();
        return -1 - left;
    }
    return SR_PROMOTED_AT(site->pc_flags + ((site->pc_flags & SR_CALL_SITE_LONG) ? 4u : 3u),
        site->pc_flags & SR_PROMOTED_SITE_MIXED ? (unsigned)cpu->m_flag << 1 | cpu->x_flag
                                                : site->pc_flags >> 24 & 3u, site->pc_flags >> 29);
}

static NOINLINE int replayed(CpuState *cpu, uint32 context, const SrPromoted *entry) {
    const int index = g_replay - 1;
    g_replay = 0;
    if (index > 0) return replay_below(cpu, context, index - 1);
    if (g_stopped[0].reason == 0) return -1 - (int)finish(cpu, context, entry); /* S is as it was on entry */
    cpu->S = g_replay_stack;
    return g_stopped[0].reason;
}

/* Code that drops a frame and jumps continues on behalf of whoever owns the
 * stack it is left with. The ordinary transfer registers an owner for every
 * activation that a jump or an indexed call enters. */
CALL_INLINE void drive(CpuState *cpu, Running *run, uint32 context) {
    const PairedTailDriver *owner = g_sr_paired_tail_driver;
    /* As after RecompStackPop, which stays at zero if a wait cleared it. */
    const int depth = g_recomp_stack_top > 0 ? g_recomp_stack_top - 1 : 0;
    if (run->driving || !(context >> 16) || (owner && owner->cpu == cpu &&
            owner->entry_stack == (uint16)context && owner->activation_depth == depth))
        return;
    run->driving = true;
    run->driver = (PairedTailDriver){g_sr_paired_tail_driver, cpu, (uint16)context, (uint8)(context >> 16), depth};
    g_sr_paired_tail_driver = &run->driver;
}

/* Finish transfers that were handed to this activation, and retire it as
 * their owner. */
static NOINLINE RecompReturn settle(CpuState *cpu, Running *run, RecompReturn left) {
    if (!run->driving) return left;
    while (left == RECOMP_RETURN_TAILCALL &&
           (!g_sr_paired_tail_owner || g_sr_paired_tail_owner == &run->driver)) {
        g_sr_paired_tail_owner = NULL;
        left = cpu_dispatch_pc_from(cpu, g_tailcall_pc24, g_tailcall_miss_s, g_tailcall_src24);
    }
    g_sr_paired_tail_driver = run->driver.previous;
    if (left != RECOMP_RETURN_TAILCALL || !g_sr_paired_tail_owner) sr_tail_drop_context();
    return left;
}

/* Run a body and then whatever it jumps to. */
CALL_INLINE int run_bodies(CpuState *cpu, Running *run, uint32 context) {
    const uint32 outer = g_owner_context;
    g_owner_context = context;
    for (;;) {
#ifdef SNESRECOMP_PROMOTED_STATS
        if (!g_sr_promoted_stats.entered && !g_sr_promoted_stats.refused) g_sr_promoted_stats.first_ran = 1;
#endif
        SR_PROMOTED_STAT(entered);
        run->stack = cpu->S;
        run->pb = cpu->PB;
        const int result = run->last->body(cpu, cpu->ram + run->stack);
        if (result != kJumped) {
            g_owner_context = outer;
            return result;
        }
        drive(cpu, run, context);
        run->last = g_jumped_to;
    }
}

/* The routine that owns this activation jumped to others, and the last of
 * them did not simply return. */
static NOINLINE int jumped_ended(CpuState *cpu, uint32 context, Running *run, int result) {
    RecompReturn left;
    if (result < 0) {
        left = (RecompReturn)(-1 - result);
    } else {
        plan_replay(cpu, result, run->pb);
        cpu->host_return_valid = (uint8)(context >> 16);
        cpu_tailcall_inherit_return_context((uint16)context, (uint8)(context >> 16));
        RecompStackPop();
        left = ordinary_entry(run->last)(cpu);
    }
    return -1 - (int)settle(cpu, run, left);
}

SNESRECOMP_HOT_CODE(sr_promoted_run)
int sr_promoted_run(CpuState *cpu, uint32 context, const SrPromoted *entry) {
    if (SR_PROMOTED_UNLIKELY(g_replay)) return replayed(cpu, context, entry);
#ifdef SNESRECOMP_PROMOTED_STATS
    if (sr_promoted_watch) sr_promoted_watch(cpu, entry->pc_flags & 0xffffffu);
    if (!g_sr_promoted_stats.first_flags) g_sr_promoted_stats.first_flags = entry->pc_flags >> 24 | 0x80000000u;
#endif
#ifdef SNESRECOMP_PROMOTED_STATS
    const bool first = !g_sr_promoted_stats.entered && !g_sr_promoted_stats.refused;
#endif
    const int refused = sr_promoted_disabled ? 7 : refusal(cpu, entry);
    if (SR_PROMOTED_UNLIKELY(refused)) {
        SR_PROMOTED_STAT(refused);
        sr_promoted_cause(entry->pc_flags & 0xffffffu, -refused);
        return 0;
    }
    Running run;
    run.last = entry;
    run.driving = false;
    const int result = run_bodies(cpu, &run, context);
#ifdef SNESRECOMP_PROMOTED_STATS
    if (first) g_sr_promoted_stats.first_whole = result <= 0 || run.last != entry;
#endif
    if (result == 0) {
        cpu->S = run.stack; /* ordinary calls leave it at their own depth */
        cpu_trace_block(cpu, return_pc(run.last));
        const RecompReturn left = finish(cpu, context, run.last);
        return -1 - (int)(run.driving ? settle(cpu, &run, left) : left);
    }
    if (result > 0) sr_promoted_cause(run.last->pc_flags & 0xffffffu, result);
    /* A cycle can end back at entry with a driver installed by an earlier
     * jump. Finish its pending transfer before the driver goes out of scope. */
    if (run.driving || run.last != entry) return jumped_ended(cpu, context, &run, result);
    if (result < 0) return result;
    if (result != 1) {
        SR_PROMOTED_STAT(stopped);
        return result;
    }
    plan_replay(cpu, result, run.pb);
    return replayed(cpu, context, entry);
}

/* Computed targets, the more recently used of a pair first. Programs use few
 * of them, a few bytes apart, so the low address bits spread them well. */
enum { kPromotedCache = 64 };
#ifndef SNESRECOMP_PROMOTED_CACHE_BSS
#define SNESRECOMP_PROMOTED_CACHE_BSS /* a port with 1 KiB of fast memory to spare can name it */
#endif
SNESRECOMP_PROMOTED_CACHE_BSS static SrPromotedTarget s_promoted_cache[kPromotedCache][2];

static const SrPromoted *search_promoted(const SrPromotedTable *table, uint32 key) {
    unsigned low = 0, high = table->count;
    while (low < high) {
        const unsigned middle = (low + high) / 2u;
        if (table->targets[middle].key < key) low = middle + 1u;
        else high = middle;
    }
    return low < table->count && table->targets[low].key == key ? table->targets[low].entry : NULL;
}

static NOINLINE const SrPromoted *find_promoted(const SrPromotedTable *table, uint32 key, SrPromotedTarget *set) {
    const SrPromotedTarget first = set[0];
    if (set[1].key == key) {
        set[0] = set[1];
    } else {
        set[0].key = key;
        set[0].entry = search_promoted(table, key);
        /* The table names the bank that owns the code, not its mirror. */
        if (!set[0].entry && (key >> 16 & 0x7fu) < 0x40u) set[0].entry = search_promoted(table, key ^ 0x800000u);
    }
    set[1] = first;
    return set[0].entry;
}

/* The promoted routine at a computed target, if it can run right now with
 * the bank that transfer leaves in PB. */
CALL_INLINE const SrPromoted *promoted_target(const CpuState *cpu, uint32 target, const SrPromotedTable *table) {
    const uint32 key = (target & 0xffffffu) | ((uint32)cpu->m_flag << 1 | cpu->x_flag) << 24;
    SrPromotedTarget *const set = s_promoted_cache[target & (kPromotedCache - 1u)];
    SR_PROMOTED_TRANSFER('d', key);
    const SrPromoted *const entry = set[0].key == key ? set[0].entry : find_promoted(table, key, set);
    if (!entry || sr_promoted_disabled || g_tailcall_context_valid ||
        sr_runner_event_enabled(SR_EVENT_MASK_DYNAMIC_DISPATCH)) return NULL;
    return refusal(cpu, entry) ? NULL : entry;
}

/* Both bodies of a computed jump run in the current activation, which the
 * ordinary transfer would retire and rebuild with the same contents. */
SNESRECOMP_HOT_CODE(sr_promoted_jump)
int sr_promoted_jump(CpuState *cpu, uint32 target, uint32 source, const SrPromotedTable *table) {
    const uint32 context = own_context();
    const uint8 pb = cpu->PB;
    /* With the frame already dropped, it may be a return in disguise. */
    if ((uint16)(cpu->S - (uint16)context) - 2u > 1u) {
        cpu->PB = (uint8)(target >> 16);
        const SrPromoted *entry = promoted_target(cpu, target, table);
        if (entry) {
            g_jumped_to = entry;
            return kJumped;
        }
        cpu->PB = pb;
    }
    return -1 - (int)sr_indirect_tail_transfer(cpu, context, target, source);
}

/* The computed pointer is still read. Only its lookup can be elided.
 * Keep the same entry and disguised-return gates as sr_promoted_jump. */
int sr_promoted_try_jump(CpuState *cpu, uint32 target, const SrPromoted *entry) {
    if (target != (entry->pc_flags & 0xffffffu) || cpu->PB != (target >> 16) ||
        (uint16)(cpu->S - (uint16)own_context()) - 2u <= 1u ||
        sr_promoted_disabled || g_tailcall_context_valid || refusal(cpu, entry))
        return 0;
    SR_PROMOTED_TRANSFER('d', entry->pc_flags & 0x03ffffffu);
    return sr_promoted_goto(entry);
}

SNESRECOMP_HOT_CODE(sr_promoted_goto)
int sr_promoted_goto(const SrPromoted *entry) {
    g_jumped_to = entry;
    return kJumped;
}

/* A called routine did not simply return. Find out what the ordinary call
 * would give its caller. The result is the caller's. */
static NOINLINE int call_ended(CpuState *cpu, uint8 *sp, const SrPromotedCall *call, CpuReturnScope *scope,
                               Running *run, int result, uint32 pc_flags, uint8 caller_pb) {
    const int is_long = (pc_flags & SR_CALL_SITE_LONG) != 0;
    const uint16 top = (uint16)(sp - cpu->ram), entered = (uint16)(top - 2 - is_long);
    RecompReturn left;
    if (result == 0) {
        cpu->S = run->stack;
        left = finish(cpu, 0x10000u | entered, run->last);
    } else if (result < 0) {
        left = (RecompReturn)(-1 - result);
    } else {
        /* Its ordinary entry makes the activation again. */
        sr_promoted_cause(run->last->pc_flags & 0xffffffu, result);
        plan_replay(cpu, result, run->pb);
        RecompStackPop();
        cpu->S = entered;
        cpu->host_return_valid = 1;
        left = ordinary_entry(run->last)(cpu);
    }
    left = settle(cpu, run, left);
    const int status = leave_call(cpu, scope, left, top, is_long, caller_pb);
    return status >= 0 ? sr_promoted_abandon(status) : sr_promoted_check(cpu, sp, call);
}

enum { kIndexedCall = 0x08000000 }; /* in the flags of a site made at run time */

/* Call a promoted routine in an activation of its own. The return address is
 * on the guest stack, S below it, and PB still the caller's. */
CALL_INLINE int light_call(CpuState *cpu, uint8 *sp, const SrPromotedCall *call,
                           const SrPromoted *entry, uint32 pc_flags) {
    const unsigned is_long = (pc_flags & SR_CALL_SITE_LONG) != 0;
    const uint16 entered = cpu->S;
    const uint8 caller_pb = cpu->PB;
    const uint32 expect = call->expect;
    CpuReturnScope scope;
    cpu_return_scope_begin(&scope, cpu, (uint32)caller_pb << 16 | call->resume,
                           (uint16)own_context(), (uint8)(2u + is_long));
    if (is_long) cpu->PB = (uint8)(pc_flags >> 16);
    g_cpu_entry_s[g_recomp_stack_top] = entered;
    g_cpu_entry_hrv[g_recomp_stack_top] = 1;
    RecompStackPush(NULL);
    Running run;
    run.last = entry;
    run.driving = false;
    if (pc_flags & kIndexedCall) drive(cpu, &run, 0x10000u | entered);
    const int result = run_bodies(cpu, &run, 0x10000u | entered);
    /* An RTL over a JSR frame also pulls the byte above it. It is a return to
     * the caller only if those three bytes say so. */
    const bool banked = !is_long && (run.last->pc_flags >> 24 & SR_PROMOTED_LONG);
    if (SR_PROMOTED_UNLIKELY(result != 0 || run.stack != entered || g_tailcall_context_valid ||
            (banked && sr_promoted_moved(sp - 1, (uint32)caller_pb << 16 | (uint16)(call->resume - 1u)))))
        return call_ended(cpu, sp, call, &scope, &run, result, pc_flags, caller_pb);
    if (run.driving) g_sr_paired_tail_driver = run.driver.previous;
    RecompStackPop();
    cpu_return_scope_end(&scope);
    cpu->PB = caller_pb;
    cpu_trace_block(cpu, return_pc(run.last));
    /* A promoted body ended it, so the rest of sr_promoted_check holds. */
    if (SR_PROMOTED_UNLIKELY((!(expect & SR_PROMOTED_ANY_WIDTHS) &&
                              ((uint32)cpu->m_flag << 1 | cpu->x_flag) != (expect & 3u)) ||
                             banked != ((expect & SR_PROMOTED_BANKED) != 0) ||
                             !bases_hold(cpu, expect, expect >> 8 & 0xffu, expect >> 16 & 0xffu, call->page))) {
        cpu->S = (uint16)(sp - cpu->ram + banked);
        return sr_promoted_check(cpu, sp, call);
    }
    return 0;
}

/* The generated record names the routine, and the planner proved its entry
 * conditions. Only the runtime's own state can still prevent it. */
static NOINLINE int call_open_slow(CpuState *cpu, uint8 *sp, const SrPromotedCall *call) {
    const SrPromotedOpen *const site = (const SrPromotedOpen *)call->site;
    const unsigned mx = site->entry->pc_flags >> 24 & 3u;
    SrCallee slots[4] = {NULL, NULL, NULL, NULL};
    slots[mx] = ordinary_entry(site->entry);
    const SrCallRoute route = {site->entry->pc_flags & 0xffffffu, slots, NULL};
    const SrCallSite at = {&route, site->pc_flags & (SR_CALL_SITE_LONG | 0xffffu)};
    cpu->S = (uint16)(sp - cpu->ram);
    const int left = sr_call_site(cpu, (uint16)own_context(), NULL, &at);
    return left >= 0 ? sr_promoted_abandon(left) : sr_promoted_check(cpu, sp, call);
}

static inline bool room_for_activation(void) {
    return g_recomp_stack_top < kRuntimeRecompStackCapacity && !g_tailcall_context_valid;
}

SNESRECOMP_HOT_CODE(sr_promoted_call_open)
int sr_promoted_call_open(CpuState *cpu, uint8 *sp, const SrPromotedCall *call) {
    const SrPromotedOpen *const site = (const SrPromotedOpen *)call->site;
    if (SR_PROMOTED_UNLIKELY(!room_for_activation())) return call_open_slow(cpu, sp, call);
    /* A callee can consume inline parameters by moving the stacked
     * return address. Only the continuation skips those bytes. */
    const uint32 pc_flags = site->pc_flags;
    const SrPromoted *entry = site->entry;
    unsigned bytes = 2u;
    if (pc_flags & SR_CALL_SITE_LONG) {
        *sp = cpu->PB;
        --sp;
        bytes = 3u;
    }
    const uint16 ret = (uint16)(pc_flags + bytes);
    sp[0] = (uint8)(ret >> 8);
    sp[-1] = (uint8)ret;
    sp += bytes - 2u;
    cpu->S = (uint16)(sp - cpu->ram - bytes);
    cpu->host_return_valid = 1;
    SR_PROMOTED_TRANSFER('o', entry->pc_flags);
    return light_call(cpu, sp, call, entry, pc_flags);
}

SNESRECOMP_HOT_CODE(sr_promoted_call_index)
int sr_promoted_call_index(CpuState *cpu, uint8 *sp, const SrPromotedCall *call) {
    const SrPromotedIndex *const site = (const SrPromotedIndex *)call->site;
    const uint16 pointer = (uint16)(site->base + cpu->X);
    /* Outside I/O space the pointer can be read again by the slow path. */
    if (room_for_activation() && (pointer < 0x1fffu || pointer >= 0x8000u || (cpu->PB & 0x40u))) {
        const uint16 ret = (uint16)(site->pc + 2u);
        sp[0] = (uint8)(ret >> 8);
        sp[-1] = (uint8)ret;
        cpu->S = (uint16)(sp - cpu->ram - 2u);
        const uint32 target = (uint32)cpu->PB << 16 | cpu_read16_bank_wrap(cpu, cpu->PB, pointer);
        const SrPromotedOpen open = {promoted_target(cpu, target, site->table),
                                     kIndexedCall | (site->pc & 0xffffu)};
        if (open.entry) {
            const SrPromotedCall direct = {&open, call->expect, call->page, call->resume};
            return sr_promoted_call_open(cpu, sp, &direct);
        }
    }
    cpu->S = (uint16)(sp - cpu->ram);
    /* It retires the activation itself when control does not come back. */
    const int left = sr_call_indexed(cpu, (uint16)own_context(), site->pc, site->base);
    return left >= 0 ? -1 - left : sr_promoted_check(cpu, sp, call);
}
#else
int sr_promoted_run(CpuState *cpu, uint32 context, const SrPromoted *entry) {
    (void)cpu; (void)context; (void)entry;
    return 0;
}
/* Promoted bodies call these, and none runs here. */
int sr_promoted_jump(CpuState *cpu, uint32 target, uint32 source, const SrPromotedTable *table) {
    (void)target;
    (void)table;
    return sr_promoted_missing(cpu, source);
}
int sr_promoted_try_jump(CpuState *cpu, uint32 target, const SrPromoted *entry) {
    (void)cpu; (void)target; (void)entry;
    return 0;
}
int sr_promoted_goto(const SrPromoted *entry) { return sr_promoted_missing(&g_cpu, entry->pc_flags & 0xffffffu); }
int sr_promoted_call_open(CpuState *cpu, uint8 *sp, const SrPromotedCall *call) {
    (void)sp;
    return sr_promoted_missing(cpu, call->resume);
}
int sr_promoted_call_index(CpuState *cpu, uint8 *sp, const SrPromotedCall *call) {
    (void)sp;
    return sr_promoted_missing(cpu, call->resume);
}
#endif

/* A short JSR with a side-effect-free path to RTS. Write the guest
 * return address before even a direct-page read that could alias it.
 * A miss leaves registers and RAM unchanged except those same two bytes. */
int sr_promoted_call_guarded(CpuState *cpu, uint8 *sp, const SrPromotedCall *call,
                             SrPromotedBody attempt) {
#if SR_PROMOTED_ENABLED
    const SrPromotedOpen *site = (const SrPromotedOpen *)call->site;
    if (room_for_activation() && !sr_promoted_disabled && !observed()) {
        const uint16 ret = (uint16)(site->pc_flags + 2u);
        sp[0] = (uint8)(ret >> 8);
        sp[-1] = (uint8)ret;
        if (attempt(cpu, sp - 2) == 0) {
            cpu->host_return_valid = 1;
            cpu->S = (uint16)(sp - cpu->ram - 2);
            cpu_trace_block(cpu, return_pc(site->entry));
            return 0;
        }
    }
#else
    (void)attempt;
#endif
    return sr_promoted_call_open(cpu, sp, call);
}

#ifdef SNESRECOMP_PROMOTED_COUNTS
SrPromotedCount g_sr_promoted_counts[SNESRECOMP_PROMOTED_COUNTS];
void sr_promoted_count(uint32 key) {
    const unsigned last = SNESRECOMP_PROMOTED_COUNTS - 1u;
    for (unsigned i = key * 2654435761u >> 16 & last, n = 0; n <= last; i = (i + 1u) & last, n++)
        if (!g_sr_promoted_counts[i].count || g_sr_promoted_counts[i].key == key) {
            g_sr_promoted_counts[i].key = key;
            ++g_sr_promoted_counts[i].count;
            return;
        }
}
#endif

SrPromotedResume g_sr_promoted_resume;
SNESRECOMP_HOT_CODE(sr_promoted_enter)
#if SNESRECOMP_COMPACT_SHIPPING
RecompReturn sr_promoted_enter(CpuState *cpu, const SrPromoted *entry,
                               RecompReturn (*ordinary)(CpuState *cpu), unsigned stack_offset) {
    const uint32 context = sr_function_enter_unnamed(cpu, (uint16)stack_offset);
#else
RecompReturn sr_promoted_enter(CpuState *cpu, const SrPromoted *entry,
                               RecompReturn (*ordinary)(CpuState *cpu), uint32 context) {
#endif
    const int at = sr_promoted_run(cpu, context, entry);
    if (at < 0) return (RecompReturn)(-1 - at);
    SR_PROMOTED_ENTERED(0x80000000u | (entry->pc_flags & 0x3ffffffu));
    g_sr_promoted_resume.context = context;
    g_sr_promoted_resume.at = at;
    return ordinary(cpu);
}

#ifdef SNESRECOMP_PROMOTED_STATS
SrPromotedStats g_sr_promoted_stats;
void (*sr_promoted_watch)(const CpuState *cpu, uint32 pc);
void (*sr_promoted_transfer)(int kind, uint32 pc_flags);
#ifndef SNESRECOMP_PROMOTED_CAUSES
#define SNESRECOMP_PROMOTED_CAUSES 4096
#endif
static SrPromotedCause g_causes[SNESRECOMP_PROMOTED_CAUSES];
static unsigned g_cause_count;
const SrPromotedCause *sr_promoted_causes(unsigned *count) {
    *count = g_cause_count;
    return g_causes;
}
void sr_promoted_cause(uint32 pc, int32 code) {
    for (unsigned i = 0; i < g_cause_count; i++)
        if (g_causes[i].pc == pc && g_causes[i].code == code) { ++g_causes[i].count; return; }
    if (g_cause_count < sizeof g_causes / sizeof *g_causes)
        g_causes[g_cause_count++] = (SrPromotedCause){pc, code, 1};
}
#endif
