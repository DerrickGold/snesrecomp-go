#ifndef SNESRECOMP_CORE_PROMOTED_INTERNAL_H
#define SNESRECOMP_CORE_PROMOTED_INTERNAL_H

#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/types.h"

/* Matches maxHeight in internal/promote. */
enum { kPromotedHeight = 24 };

/* Tests compare a routine with its own ordinary body by setting this. */
extern int sr_promoted_disabled;

/* Whether a write of this value to MDMAEN can run a callback. */
bool sr_promoted_dma_hosts(uint32 channels);

#ifdef SNESRECOMP_PROMOTED_STATS
typedef struct SrPromotedStats {
    unsigned long long entered, refused, stopped, chains;
    unsigned first_flags; /* entry flags of the first routine run */
    unsigned first_ran;   /* and whether its own body ran, */
    unsigned first_whole; /* to the end, without handing anything back */
} SrPromotedStats;
extern SrPromotedStats g_sr_promoted_stats;
/* Told of every routine that has a promoted body, run or not. May be NULL. */
extern void (*sr_promoted_watch)(const CpuState *cpu, uint32 pc);
/* Told of every open call ('o') and every computed target looked up ('d'),
 * with its PC and widths. May be NULL. */
extern void (*sr_promoted_transfer)(int kind, uint32 pc_flags);
#define SR_PROMOTED_TRANSFER(kind, pc_flags) \
    ((void)(sr_promoted_transfer && (sr_promoted_transfer(kind, pc_flags), 1)))
#define SR_PROMOTED_STAT(name) ((void)++g_sr_promoted_stats.name)
/* Why routines fall back, by entry PC. Code 1 is a chain that stopped in a
 * callee, n > 1 the SR_PROMOTED_AT a body handed back at, and a negative code the
 * first entry condition that failed, or from -11 the first one behind a call
 * (then the PC is the last ordinary block). */
typedef struct SrPromotedCause { uint32 pc; int32 code; uint32 count; } SrPromotedCause;
const SrPromotedCause *sr_promoted_causes(unsigned *count);
void sr_promoted_cause(uint32 pc, int32 code);
#else
#define SR_PROMOTED_STAT(name) ((void)0)
#define SR_PROMOTED_TRANSFER(kind, pc_flags) ((void)0)
#define sr_promoted_cause(pc, code) ((void)0)
#endif
#endif
