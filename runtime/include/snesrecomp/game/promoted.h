#ifndef SNESRECOMP_GAME_PROMOTED_H
#define SNESRECOMP_GAME_PROMOTED_H

#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/trace.h"

#ifdef __cplusplus
extern "C" {
#endif

/* A promoted body keeps the guest's registers and arithmetic flags in C
 * locals and addresses low work RAM directly. It is compiled next to the
 * ordinary body of the same routine, which stays the authority on anything
 * the promoted one cannot prove. Code that several routines contain is one
 * body, which they all end in.
 *
 * A body receives the address in work RAM that the guest S points at when
 * its routine is entered. It returns 0 at the guest's RTS or RTL, with every
 * register it changed stored. Any other result means it stopped before a
 * block, with CpuState exact for that block:
 *    1      a callee stopped. Its call chain is recorded for the runtime.
 *    2      it jumped to the routine the runtime looked up. Only routines
 *           with an activation do that.
 *    n > 1  continue ordinarily at the block SR_PROMOTED_AT names.
 *    < 0    the runtime finished the routine and popped its activation, with
 *           -1 - RecompReturn. */
typedef int (*SrPromotedBody)(CpuState *cpu, uint8 *sp);
/* A block of the routine: its PC in the current bank, and the widths it was
 * decoded at, M << 1 | X. The ordinary body has one block for each pair it
 * expects there and does not always look at the live widths. From bit 19, a
 * number tells blocks apart that agree in all that but not in what a later
 * PLP pulls. */
#define SR_PROMOTED_AT(pc, mx, twin) (0x40000 | (int)(twin) << 19 | (int)(mx) << 16 | (int)(uint16)(pc))

enum {
    SR_PROMOTED_X = 1u, SR_PROMOTED_M = 2u,
    SR_PROMOTED_NEEDS_BANK = 4u, /* DB reaches low work RAM below $2000 */
    SR_PROMOTED_NEEDS_PAGE = 8u, /* D is even and leaves room for indexes */
    SR_PROMOTED_NEEDS_PB = 16u,  /* the body pushes its bank, as PB has it: either mirror */
    SR_PROMOTED_LONG = 32u,      /* returns with RTL */
    SR_PROMOTED_EXACT_BANK = 64u, SR_PROMOTED_EXACT_PAGE = 128u,
};

typedef struct SrPromoted {
    SrPromotedBody body;
    uint32 pc_flags;      /* entry PC, with the flags from bit 24 */
    uint32 returns_bank;  /* place of an RTS or RTL in the body, PB from bit 16, exact DB from bit 24 */
    uint8 below, above;   /* guest stack below S in words of four bytes, and above it */
    uint16 page;          /* exact D */
} SrPromoted;

/* A direct call or jump between promoted bodies, for rebuilding the
 * activation it skipped. */
typedef struct SrPromotedSite {
    RecompReturn (*callee)(CpuState *cpu); /* ordinary entry at these widths */
    uint32 pc_flags; /* PC in the caller's bank, the bank entered from bit 16,
                        the widths of the block behind it from bit 24 and
                        its twin number from bit 29 */
} SrPromotedSite;
/* With those, SR_CALL_SITE_LONG and: */
enum {
    SR_PROMOTED_SITE_TAIL = 0x08000000u, /* a jump. The callee takes over the activation. */
    SR_PROMOTED_SITE_MIXED = 0x10000000u, /* the live widths select the block behind it */
};
/* What has to hold when the runtime comes back to a promoted body. Flags as
 * for an entry, PB from bit 8, DB from bit 16 and the twin number of the
 * block behind the call from bit 24. */
enum {
    SR_PROMOTED_ANY_WIDTHS = 32u,
    /* PHK, then JSR to a routine that ends in RTL: S comes back one higher. */
    SR_PROMOTED_BANKED = 0x08000000u,
    /* The ordinary body has a block for each pair of widths there. Without
     * this it continues at the one in the low bits, whatever the widths. */
    SR_PROMOTED_SELECTS = 0x10000000u,
};
typedef struct SrPromotedCall {
    const void *site; /* for the function that takes this record */
    uint32 expect;
    uint16 page;
    uint16 resume; /* PC behind the call, to continue at when something differs */
} SrPromotedCall;
/* The promoted routines a computed transfer can reach, sorted by key: the
 * entry PC, and its widths from bit 24 as in pc_flags. */
typedef struct SrPromotedTarget {
    uint32 key;
    const SrPromoted *entry;
} SrPromotedTarget;
typedef struct SrPromotedTable {
    unsigned count;
    const SrPromotedTarget *targets;
} SrPromotedTable;
typedef struct SrPromotedIndex {
    uint32 pc; /* of the JSR (abs,X) */
    uint16 base;
    const SrPromotedTable *table;
} SrPromotedIndex;
/* A call to a promoted routine that needs its own activation. */
typedef struct SrPromotedOpen {
    const SrPromoted *entry;
    uint32 pc_flags; /* as in SrPromotedSite */
} SrPromotedOpen;

#if defined(__GNUC__) || defined(__clang__)
#define SR_PROMOTED_UNLIKELY(test) __builtin_expect(!!(test), 0)
#else
#define SR_PROMOTED_UNLIKELY(test) (test)
#endif
/* A port may place or budget individual bodies. */
#ifndef SR_PROMOTED_CODE
#define SR_PROMOTED_CODE(name)
#endif
#define SR_PROMOTED_UNUSED(...) ((void)(__VA_ARGS__))
/* Define SNESRECOMP_PROMOTED_COUNTS as a power of two above the number of
 * bodies to count how often each one runs, by PC and widths, M << 1 | X, from
 * bit 24. Bit 31 counts what an ordinary body did instead, all or the rest. */
#ifdef SNESRECOMP_PROMOTED_COUNTS
typedef struct SrPromotedCount {
    uint32 key, count;
} SrPromotedCount;
extern SrPromotedCount g_sr_promoted_counts[SNESRECOMP_PROMOTED_COUNTS];
void sr_promoted_count(uint32 key);
#define SR_PROMOTED_ENTERED(key) sr_promoted_count(key)
#else
#define SR_PROMOTED_ENTERED(key) ((void)0)
#endif

/* Stand in generated code only for the promoted-body check: a block ran to its
 * end, or went back to the ordinary body for a reason. Keys are like entries. */
#ifndef SR_PROMOTED_BLOCK
#define SR_PROMOTED_BLOCK(key) ((void)0)
#endif
#ifndef SR_PROMOTED_BACK
#define SR_PROMOTED_BACK(key, why) ((void)0)
#endif

/* The guest keeps the low byte of a word first. Where the host is known to do
 * the same, a word at an even offset is one access and half a register is one
 * byte. Anything else gets C that does not depend on the order of bytes. Set
 * SNESRECOMP_PROMOTED_PORTABLE=1 to use that everywhere, as a test of it. */
#if SNESRECOMP_PROMOTED_PORTABLE
#elif defined(__BYTE_ORDER__) && __BYTE_ORDER__ == __ORDER_LITTLE_ENDIAN__ && \
    (defined(__GNUC__) || defined(__clang__))
#define SR_PROMOTED_SAME_ORDER 1
typedef uint16 __attribute__((may_alias)) sr_aliased16;
#elif defined(_MSC_VER) /* every target is little-endian, and any pointer may alias */
#define SR_PROMOTED_SAME_ORDER 1
typedef uint16 sr_aliased16;
#endif
/* One half of the sixteen-bit accumulator. */
static inline uint32 sr_promoted_low(const uint16 *reg) {
#ifdef SR_PROMOTED_SAME_ORDER
    return ((const uint8 *)reg)[0];
#else
    return *reg & 0xffu;
#endif
}
static inline uint32 sr_promoted_high(const uint16 *reg) {
#ifdef SR_PROMOTED_SAME_ORDER
    return ((const uint8 *)reg)[1];
#else
    return (uint32)*reg >> 8;
#endif
}
static inline void sr_promoted_put_low(uint16 *reg, uint32 value) {
#ifdef SR_PROMOTED_SAME_ORDER
    ((uint8 *)reg)[0] = (uint8)value;
#else
    *reg = (uint16)((*reg & 0xff00u) | (value & 0xffu));
#endif
}
static inline void sr_promoted_put_high(uint16 *reg, uint32 value) {
#ifdef SR_PROMOTED_SAME_ORDER
    ((uint8 *)reg)[1] = (uint8)value;
#else
    *reg = (uint16)((*reg & 0xffu) | (value & 0xffu) << 8);
#endif
}

/* Run the promoted body if its entry conditions hold. The result is negative
 * when the routine is finished and its activation is already popped, as
 * -1 - RecompReturn. Zero starts the ordinary body from the top, and any
 * other value is an SR_PROMOTED_AT to continue it at. */
int sr_promoted_run(CpuState *cpu, uint32 entry_context, const SrPromoted *entry);

/* The whole entry of a routine that has a promoted body. What the body leaves
 * goes to the ordinary one, a function of its own that a port can keep apart.
 * That takes its entry locals and where to start from here before anything
 * else. Its signature stays the one of every generated routine. */
#if SNESRECOMP_COMPACT_SHIPPING
RecompReturn sr_promoted_enter(CpuState *cpu, const SrPromoted *entry,
                               RecompReturn (*ordinary)(CpuState *cpu), unsigned stack_offset);
#define SR_PROMOTED_ENTER(cpu, entry, ordinary, name, pc_mx, stack_offset) \
    sr_promoted_enter(cpu, entry, ordinary, stack_offset)
#else
RecompReturn sr_promoted_enter(CpuState *cpu, const SrPromoted *entry,
                               RecompReturn (*ordinary)(CpuState *cpu), uint32 context);
#define SR_PROMOTED_ENTER(cpu, entry, ordinary, name, pc_mx, stack_offset) \
    sr_promoted_enter(cpu, entry, ordinary, sr_function_enter(cpu, name, pc_mx, stack_offset))
#endif
typedef struct SrPromotedResume {
    uint32 context; /* as sr_function_enter returns it */
    int at;         /* as sr_promoted_run does */
} SrPromotedResume;
extern SrPromotedResume g_sr_promoted_resume;
/* Most of these bodies hardly ever run once there is a promoted one. The mark
 * tells the compiler to keep them small and out of the way. A port that puts
 * them somewhere of its own can define another. */
#ifndef SR_PROMOTED_ORDINARY
#if defined(__GNUC__) || defined(__clang__)
#define SR_PROMOTED_ORDINARY __attribute__((noinline, cold))
#else
#define SR_PROMOTED_ORDINARY
#endif
#endif

/* Small leaf copies are private to a loop in the same translation unit. */
#ifndef SR_PROMOTED_LEAF
#if defined(__GNUC__) || defined(__clang__)
#define SR_PROMOTED_LEAF static inline __attribute__((always_inline))
#else
#define SR_PROMOTED_LEAF static inline
#endif
#endif

/* Record one call on the way out of a stopped chain. Returns 1. A zero
 * reason means the callee finished but does not return to its caller. */
int sr_promoted_unwind(CpuState *cpu, const SrPromotedSite *site, int reason, uint8 *sp);
/* Does the machine still match the body? Zero continues in it. Anything else
 * is the body's result. */
int sr_promoted_check(CpuState *cpu, const uint8 *sp, const SrPromotedCall *call);
/* A call through the runtime, with every register but S already stored, and
 * then that check. They differ in the record at call->site. */
int sr_promoted_call_row(CpuState *cpu, uint8 *sp, const SrPromotedCall *call);   /* SrRowCallSite */
int sr_promoted_call_site(CpuState *cpu, uint8 *sp, const SrPromotedCall *call);  /* SrCallSite */
int sr_promoted_call_index(CpuState *cpu, uint8 *sp, const SrPromotedCall *call); /* SrPromotedIndex */
int sr_promoted_call_open(CpuState *cpu, uint8 *sp, const SrPromotedCall *call);  /* SrPromotedOpen */
int sr_promoted_call_guarded(CpuState *cpu, uint8 *sp, const SrPromotedCall *call, SrPromotedBody attempt);
/* Store the flags at a plain return. Each gives the body's result, zero. */
int sr_promoted_exit_nz(CpuState *cpu, uint32 nv, uint32 zv);
int sr_promoted_exit_nzc(CpuState *cpu, uint32 nv, uint32 zv, uint32 c);
int sr_promoted_exit_nzcv(CpuState *cpu, uint32 nv, uint32 zv, uint32 cv); /* V in bit 15 */
void sr_promoted_pull_status(CpuState *cpu, uint32 status);

/* The ways an open body leaves. CpuState is exact and each call retires the
 * current activation, so the body returns the result unchanged. */
int sr_promoted_abandon(int result);                           /* nonlocal call result */
int sr_promoted_return(CpuState *cpu, uint32 source, unsigned flags); /* unusual frame */
int sr_promoted_jump(CpuState *cpu, uint32 target, uint32 source, const SrPromotedTable *table); /* computed JMP */
/* Return zero to retry the ordinary computed transfer with the live target. */
int sr_promoted_try_jump(CpuState *cpu, uint32 target, const SrPromoted *entry);
int sr_promoted_goto(const SrPromoted *entry);                 /* JMP to a promoted routine */
int sr_promoted_tail(CpuState *cpu, uint32 address);           /* routine in this bank */
int sr_promoted_far(CpuState *cpu, RecompReturn (*target)(CpuState *cpu), uint32 address);
RecompReturn sr_promoted_missing(CpuState *cpu, uint32 pc);    /* no block at these widths */
int sr_promoted_interrupt(CpuState *cpu);                      /* RTI */
/* Entry stack and paired-caller bit of the activation this body runs in. */
uint32 sr_promoted_context(void);
/* The word an indirect jump reads, which never leaves its bank. */
uint32 sr_promoted_pointer(CpuState *cpu, uint32 bank, uint32 address);

/* The registers behind which the game module can have a callback that sees
 * CpuState: the vertical blank flag for reads, INIDISP and the ports of the
 * sound CPU for writes. The planner has the same list, in host.go. A write to
 * MDMAEN is on it only if the DMA it starts gets to one of these. */
enum {
    SR_HOST_RDNMI = 0x4210,
    SR_HOST_INIDISP = 0x2100,
    SR_HOST_PORTS = 0x2140,
    SR_HOST_PORT_COUNT = 4,
    SR_HOST_MDMAEN = 0x420b
};
static inline bool sr_host_read(uint32 reg) { return reg == SR_HOST_RDNMI; }
static inline bool sr_host_write(uint32 reg) { return reg == SR_HOST_INIDISP || reg - SR_HOST_PORTS < SR_HOST_PORT_COUNT; }
/* Bus accesses by 24-bit address. None of them reads the CPU's registers. One
 * that would get to a register with a callback does nothing at all and says
 * so: a read with SR_PROMOTED_HOST, the others with a result that is not
 * zero. Where that is possible the body then hands the instruction back. */
#define SR_PROMOTED_HOST 0x80000000u
uint32 sr_promoted_read8(CpuState *cpu, uint32 address);
uint32 sr_promoted_read16(CpuState *cpu, uint32 address);
#if SNESRECOMP_FAST_BUS_DSP1_WORDS
int sr_promoted_raster(CpuState *cpu, uint32 status, uint32 data,
                       uint32 ab, uint32 cd, uint32 rows);
#endif
uint32 sr_promoted_write8(CpuState *cpu, uint32 address, uint32 value);
uint32 sr_promoted_write16(CpuState *cpu, uint32 address, uint32 value);
uint32 sr_promoted_move(CpuState *cpu, uint32 banks, uint32 x, uint32 y,
                        uint32 count, int delta);
/* The same question alone, for something that does more than one access. */
uint32 sr_promoted_hosts(uint32 address, unsigned width);

/* Does the three-byte frame at sp[1] still return to this address? */
static inline int sr_promoted_moved(const uint8 *sp, uint32 frame) {
    return (sp[0] | (uint32)sp[1] << 8 | (uint32)sp[2] << 16) != frame;
}

static inline uint32 sr_ram16(const uint8 *p) { return p[0] | (uint32)p[1] << 8; }
static inline void sr_ram16_put(uint8 *p, uint32 value) {
    p[0] = (uint8)value;
    p[1] = (uint8)(value >> 8);
}
/* The compiler proved these offsets even. The run check proves the base. */
static inline uint32 sr_ram16e(const uint8 *p) {
#ifdef SR_PROMOTED_SAME_ORDER
    return *(const sr_aliased16 *)(const void *)p;
#else
    return sr_ram16(p);
#endif
}
static inline void sr_ram16e_put(uint8 *p, uint32 value) {
#ifdef SR_PROMOTED_SAME_ORDER
    *(sr_aliased16 *)(void *)p = (uint16)value;
#else
    sr_ram16_put(p, value);
#endif
}

static inline uint32 sr_low_read8(CpuState *cpu, const uint8 *ram, uint32 offset, uint32 address) {
    return offset < 0x2000u ? ram[offset] : sr_promoted_read8(cpu, address);
}
static inline uint32 sr_low_read16(CpuState *cpu, const uint8 *ram, uint32 offset, uint32 address) {
    return offset < 0x1fffu ? sr_ram16(ram + offset) : sr_promoted_read16(cpu, address);
}
static inline uint32 sr_low_read16e(CpuState *cpu, const uint8 *ram, uint32 offset, uint32 address) {
    return offset < 0x1fffu ? sr_ram16e(ram + offset) : sr_promoted_read16(cpu, address);
}
static inline uint32 sr_low_pointer(CpuState *cpu, const uint8 *ram, uint32 offset) {
    if (offset < 0x1fffu) return sr_ram16(ram + offset);
    const uint32 low = sr_promoted_read8(cpu, offset);
    return low | sr_promoted_read8(cpu, (offset + 1u) & 0xffffu) << 8;
}
static inline uint32 sr_low_write8(CpuState *cpu, uint8 *ram, uint32 offset, uint32 address, uint32 value) {
    if (offset >= 0x2000u) return sr_promoted_write8(cpu, address, value);
    ram[offset] = (uint8)value;
    return 0;
}
static inline uint32 sr_low_write16(CpuState *cpu, uint8 *ram, uint32 offset, uint32 address, uint32 value) {
    if (offset >= 0x1fffu) return sr_promoted_write16(cpu, address, value);
    sr_ram16_put(ram + offset, value);
    return 0;
}
static inline uint32 sr_low_write16e(CpuState *cpu, uint8 *ram, uint32 offset, uint32 address, uint32 value) {
    if (offset >= 0x1fffu) return sr_promoted_write16(cpu, address, value);
    sr_ram16e_put(ram + offset, value);
    return 0;
}

static inline bool sr_promoted_low_bank(uint32 bank) {
    return !(bank & 0x40u) || bank == 0x7eu;
}
static inline bool sr_promoted_low_page(uint32 page) {
    return page <= 0x1e00u && !(page & 1u);
}
/* ADC, or SBC with bit 1 of kind, in decimal mode, on words with bit 0. The
 * result has the carry in bit 16 and the overflow in bit 17. */
uint32 sr_promoted_decimal(uint32 lhs, uint32 rhs, uint32 carry, unsigned kind);
static inline void sr_promoted_widths(CpuState *cpu, unsigned m, unsigned x) {
    cpu->m_flag = (uint8)m;
    cpu->x_flag = (uint8)x;
}
/* The status byte PHP stores, without the width bits. */
static inline uint32 sr_promoted_status(const CpuState *cpu, uint32 nv, uint32 zv,
                                        uint32 c, uint32 vv) {
    return (nv >> 31) << 7 | (vv >> 15 & 1u) << 6 | (uint32)cpu->_flag_I << 2 |
           (uint32)(zv == 0) << 1 | c;
}

#ifdef __cplusplus
}
#endif
#endif
