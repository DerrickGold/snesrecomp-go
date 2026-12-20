#ifndef SNESRECOMP_RUNTIME_CONFIG_H
#define SNESRECOMP_RUNTIME_CONFIG_H

/* A Super FX board requires a translated program and explicit device
 * attachment. All runtime and generated sources must agree on this switch. */
#ifndef SNESRECOMP_SUPERFX
#define SNESRECOMP_SUPERFX 0
#endif

#ifndef SNESRECOMP_HOT_CODE
#define SNESRECOMP_HOT_CODE(name)
#endif

/* The runtime of promoted bodies. Without any such body 0 leaves it out, and
 * what it needs elsewhere. */
#ifndef SNESRECOMP_PROMOTED
#define SNESRECOMP_PROMOTED 1
#endif

/* Defaults for the hosted runtime. Embedded builds may supply these settings
 * with compiler definitions or a forced include shared by the runtime and the
 * generated game. A port owns any linker section attributes it supplies. */
/* Optional placement of the second dispatch probe and DSP input helpers. */
#ifndef SNESRECOMP_HOT_TRANSFER
#define SNESRECOMP_HOT_TRANSFER(name)
#endif
#ifndef SNESRECOMP_HOT_DISPATCH
#define SNESRECOMP_HOT_DISPATCH(name)
#endif
/* Separate placement hooks for small instruction helpers and larger
 * video routines. Default to the existing runtime layout. */
#ifndef SNESRECOMP_HOT_PACKED_HELPER
#define SNESRECOMP_HOT_PACKED_HELPER(name)
#endif
#ifndef SNESRECOMP_HOT_VIDEO
#define SNESRECOMP_HOT_VIDEO(name) SNESRECOMP_HOT_CODE(name)
#endif
#ifndef SNESRECOMP_HOT_VIDEO_DISPATCH
#define SNESRECOMP_HOT_VIDEO_DISPATCH(name) SNESRECOMP_HOT_DISPATCH(name)
#endif
#ifndef SNESRECOMP_HOT_DISPATCH_BSS
#define SNESRECOMP_HOT_DISPATCH_BSS
#endif
#ifndef SNESRECOMP_HOT_DISPATCH_DATA
#define SNESRECOMP_HOT_DISPATCH_DATA
#endif
#ifndef SNESRECOMP_HOT_BSS
#define SNESRECOMP_HOT_BSS
#endif
#ifndef SNESRECOMP_HOT_DATA
#define SNESRECOMP_HOT_DATA
#endif

/* The generated table and all runtime users must agree on the row layout. */
#ifndef SNESRECOMP_SPARSE_DISPATCH
#define SNESRECOMP_SPARSE_DISPATCH 0
#endif

#ifndef SNESRECOMP_MINIMAL_ENTRY_DIAGNOSTICS
#define SNESRECOMP_MINIMAL_ENTRY_DIAGNOSTICS 0
#endif
#ifndef SNESRECOMP_MINIMAL_ACTIVATION_STACK
#define SNESRECOMP_MINIMAL_ACTIVATION_STACK 0
#endif
#ifndef SNESRECOMP_COUNT_WATCHDOG_HEADERS
#define SNESRECOMP_COUNT_WATCHDOG_HEADERS 1
#endif

/* Full records CPU state and reports execution events. Ring records only
 * block PCs. Latest keeps a single PC and leaves the history ring empty.
 * SNESRECOMP_TRACE takes precedence and enables the full path. */
/* How generated code reaches memory.
 * 0: every access calls the general bus function, which works out what the
 *    address is.
 * 1: an access whose bank the compiler can see is zero (direct page, stack,
 *    absolute bank-zero operands) calls a bank-zero entry point instead. It
 *    takes one argument fewer and tries low RAM first, so the call site is
 *    smaller and the common case shorter. A 16-bit direct-page read becomes
 *    one call where it was two.
 * 2: as 1, and low RAM is read at the call site with no call at all. This
 *    grows each site, so set it for the files whose code is shared or hot
 *    rather than for everything.
 *    Stores to low RAM are inline as well in a compact shipping build, whose
 *    runtime refuses the memory-write subscriptions an inline store would
 *    not serve. Other builds keep stores on the entry points, which raise
 *    the event.
 * SNESRECOMP_FAST_BUS_HIROM_SIZE names the size of a HiROM image the build
 * is known to use (a positive power of two). Level 2 then maps the upper half
 * of a bank directly, reading either the resident image or the platform ROM
 * pager. This is an explicit mapper/size contract, not inferred from a replay.
 * Shadow-validation and Super FX builds retain the dynamic mapper so
 * direct HiROM reads cannot bypass validation or an active bus grant. */
/* Share repeated packed bus tests to free executable storage on split
 * targets. A platform can allocate the saved space to other hot routines.
 * Keep this off on ports without a corresponding placement policy. */
#define SNESRECOMP_HAS_SHARED_BUS 1
#ifndef SNESRECOMP_SHARED_BUS
#define SNESRECOMP_SHARED_BUS 0
#endif

#ifndef SNESRECOMP_FAST_BUS
#define SNESRECOMP_FAST_BUS 0
#endif
#if SNESRECOMP_FAST_BUS < 0 || SNESRECOMP_FAST_BUS > 2
#error Invalid SNESRECOMP_FAST_BUS
#endif
#if defined(SNESRECOMP_FAST_BUS_HIROM_SIZE) && \
    (!SNESRECOMP_FAST_BUS_HIROM_SIZE || (SNESRECOMP_FAST_BUS_HIROM_SIZE & (SNESRECOMP_FAST_BUS_HIROM_SIZE - 1)))
#error SNESRECOMP_FAST_BUS_HIROM_SIZE must be a power of two
#endif

/* Combine short and long dispatch-row calls for unobserved low WRAM frames.
 * Trace, recorder and non-shipping builds retain the ordinary entry path. */
#ifndef SNESRECOMP_FAST_WRAM_CALLS
#define SNESRECOMP_FAST_WRAM_CALLS 0
#endif

/* Keep the historical resident-HiROM default, but allow any cartridge port
 * to select guarded DSP word transfers independently of its ROM storage. */
#ifndef SNESRECOMP_FAST_BUS_DSP1_WORDS
#ifdef SNESRECOMP_FAST_BUS_HIROM_SIZE
#define SNESRECOMP_FAST_BUS_DSP1_WORDS 1
#else
#define SNESRECOMP_FAST_BUS_DSP1_WORDS 0
#endif
#endif

/* Coalesce consecutive HDMA register writes only when intermediate state is
 * unobserved. Independent of ROM storage and CPU code representation.
 * Zero retains the byte path for equivalence tests and target comparisons. */
#ifndef SNESRECOMP_HDMA_WORD_WRITES
#define SNESRECOMP_HDMA_WORD_WRITES 1
#endif

/* A platform can guarantee a cache-only physical ROM peek. */
#ifndef SNESRECOMP_ROM_PEEK
#define SNESRECOMP_ROM_PEEK 0
#endif
/* Optional fast paths. Word access requires the platform read16 hook.
 * HDMA repeat reuses an active descriptor for unobserved WRAM pairs. */
#ifndef SNESRECOMP_ROM_WORD_ACCESS
#define SNESRECOMP_ROM_WORD_ACCESS 0
#endif
/* An explicitly registered read-only line sink may consume contiguous
 * runs without an observer, descriptor change or interrupt. */
#ifndef SNESRECOMP_HDMA_MATRIX_SPANS
#define SNESRECOMP_HDMA_MATRIX_SPANS 0
#endif
/* A read-only span sink can also consume rows of unchanged scroll and
 * window pairs from direct WRAM tables, independent of matrix planning. */
#ifndef SNESRECOMP_HDMA_STABLE_SPANS
#define SNESRECOMP_HDMA_STABLE_SPANS 0
#endif
#ifndef SNESRECOMP_HDMA_MATRIX_PLAN
#define SNESRECOMP_HDMA_MATRIX_PLAN 0
#endif
#ifndef SNESRECOMP_HDMA_REPEAT_FAST
#define SNESRECOMP_HDMA_REPEAT_FAST 0
#endif

/* Expose optional compiler clock hints during block callbacks only. */
#ifndef SNESRECOMP_BLOCK_CLOCK_HINTS
#define SNESRECOMP_BLOCK_CLOCK_HINTS 0
#endif
/* Let one adapter supply a side-effect-free negative deadline check
 * before a full clock checkpoint. See game/clock_inline.h. */
#ifndef SNESRECOMP_BLOCK_CLOCK_INLINE
#define SNESRECOMP_BLOCK_CLOCK_INLINE 0
#endif
/* Allow a clock owner to authorize proven WRAM loop prefixes. */
#ifndef SNESRECOMP_BLOCK_CLOCK_LOOPS
#define SNESRECOMP_BLOCK_CLOCK_LOOPS 0
#endif

/* A clock owner may also authorize ordered VRAM stores when its
 * reservation stops before every scanout, HDMA and other observer. */
#ifndef SNESRECOMP_BLOCK_CLOCK_VRAM
#define SNESRECOMP_BLOCK_CLOCK_VRAM 0
#endif

/* Allow proved CPU-only paths to advance between scheduler deadlines. */
#ifndef SNESRECOMP_BLOCK_CLOCK_WINDOWS
#define SNESRECOMP_BLOCK_CLOCK_WINDOWS 0
#endif
#define SNESRECOMP_BLOCK_TRACE_FULL 0
#define SNESRECOMP_BLOCK_TRACE_RING 1
#define SNESRECOMP_BLOCK_TRACE_LATEST 2
#ifndef SNESRECOMP_BLOCK_TRACE_MODE
#define SNESRECOMP_BLOCK_TRACE_MODE SNESRECOMP_BLOCK_TRACE_FULL
#endif
#if SNESRECOMP_BLOCK_TRACE_MODE < SNESRECOMP_BLOCK_TRACE_FULL || \
    SNESRECOMP_BLOCK_TRACE_MODE > SNESRECOMP_BLOCK_TRACE_LATEST
#error Invalid SNESRECOMP_BLOCK_TRACE_MODE
#endif
/* Keep the full scheduling and observer contract in small builds that
 * only need PC history. Trace builds always retain the diagnostic fields. */
#ifndef SNESRECOMP_BLOCK_TRACE_AUX
#define SNESRECOMP_BLOCK_TRACE_AUX 1
#endif
/* When recording only the most recent PC, allow the unused history
 * storage to live outside a platform's fast data section. */
#ifndef SNESRECOMP_COLD_BLOCK_HISTORY
#define SNESRECOMP_COLD_BLOCK_HISTORY 0
#endif
#ifndef SNESRECOMP_BLOCK_TRACE_CAPACITY
#define SNESRECOMP_BLOCK_TRACE_CAPACITY 1024
#endif
#if SNESRECOMP_BLOCK_TRACE_CAPACITY <= 0 || \
    (SNESRECOMP_BLOCK_TRACE_CAPACITY & (SNESRECOMP_BLOCK_TRACE_CAPACITY - 1)) != 0
#error SNESRECOMP_BLOCK_TRACE_CAPACITY must be a positive power of two
#endif

/* Entries in the dispatch cache, which remembers where the registry search
 * for a guest address and width ended; two to a set. Zero disables it. The
 * registry is a constant of the program, so an entry never goes stale. */
#ifndef SNESRECOMP_DISPATCH_CACHE
#define SNESRECOMP_DISPATCH_CACHE 256
#endif
#if SNESRECOMP_DISPATCH_CACHE < 0 || SNESRECOMP_DISPATCH_CACHE == 1 || \
    (SNESRECOMP_DISPATCH_CACHE & (SNESRECOMP_DISPATCH_CACHE - 1)) != 0
#error SNESRECOMP_DISPATCH_CACHE must be zero or a power of two of at least two
#endif

#ifndef SNESRECOMP_BATCH_APU_POLLS
#define SNESRECOMP_BATCH_APU_POLLS 1
#endif
/* Only an external backend which queues elapsed cycles for a separate
 * consumer and has no synchronous port policy may opt into this. */
#ifndef SNESRECOMP_COALESCE_EXTERNAL_APU
#define SNESRECOMP_COALESCE_EXTERNAL_APU 0
#endif
#ifndef SNESRECOMP_LOCAL_DSP
#define SNESRECOMP_LOCAL_DSP 1
#endif
#ifndef SNESRECOMP_EXTERNAL_SPC_PC_HISTOGRAM
#define SNESRECOMP_EXTERNAL_SPC_PC_HISTOGRAM 0
#endif
#ifndef SNESRECOMP_EDGE_DIGEST_BUFFER_BYTES
#define SNESRECOMP_EDGE_DIGEST_BUFFER_BYTES (64 * 1024)
#endif

#endif
