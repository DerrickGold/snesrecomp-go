#ifndef SNESRECOMP_GSU_H
#define SNESRECOMP_GSU_H

#include <stdbool.h>
#include <stdint.h>
#include "snesrecomp/fixed_math.h"

/* Define when compiling the generated program if the board always supplies
 * two-byte aligned RAM. The program advertises the requirement to sr_gsu_init,
 * so a separately built runtime can still reject an unaligned buffer. */
#ifndef SNESRECOMP_GSU_ALIGNED_RAM
#define SNESRECOMP_GSU_ALIGNED_RAM 0
#endif

#ifdef __cplusplus
extern "C" {
#endif

struct Cart;
typedef struct SrGsu SrGsu;

/* Optional diagnostic sink. A direct edge can bypass updates to g->pc.
 * The explicit guest address, not the materialized state, identifies work.
 * Launch, dispatch and optimization events retire zero. The remaining
 * categories partition the guest instruction budget. No ABI or state cost. */
typedef enum {
    SR_GSU_WORK_LAUNCH, SR_GSU_WORK_DISPATCH, SR_GSU_WORK_REGION,
    SR_GSU_WORK_SCALAR, SR_GSU_WORK_HOOK, SR_GSU_WORK_FILL,
    SR_GSU_WORK_PLOT, SR_GSU_WORK_Q15, SR_GSU_WORK_DIVISION,
    /* Counts of applied transformations. The original guest instructions
     * already count toward SR_GSU_WORK_REGION. Each pair is one event. */
    SR_GSU_WORK_LOCAL, SR_GSU_WORK_ROM_PAIR, SR_GSU_WORK_READ_PAIR,
    SR_GSU_WORK_COPY_PAIR, SR_GSU_WORK_PAGE,
    /* One event per executed tail iteration. Blocks still retire as regions. */
    SR_GSU_WORK_LOOP_TAIL, SR_GSU_WORK_ROM_STREAM,
    /* Full mask steps include the shift, both branches, slots and any PLOT. */
    SR_GSU_WORK_MASK,
    /* Zero-credit events within ordinary counted regions. */
    SR_GSU_WORK_MATH, SR_GSU_WORK_DOT, SR_GSU_WORK_SCALE,
    SR_GSU_WORK_SIGNED, SR_GSU_WORK_GUARDED, SR_GSU_WORK_KINDS
} SrGsuWork;
#if defined(SNESRECOMP_GSU_PROFILE) && SNESRECOMP_GSU_PROFILE
void sr_gsu_account(const SrGsu *instance, uint32_t pc, SrGsuWork kind, unsigned count);
#define SR_GSU_ACCOUNT(g, pc, kind, count) sr_gsu_account((g), (pc), (kind), (count))
#else
#define SR_GSU_ACCOUNT(g, pc, kind, count) ((void)0)
#endif

/* A marked PC offers a synchronous replacement. The GSU state is a
 * temporary copy, but RAM and other external resources are shared. Return
 * zero without side effects to decline. Otherwise return the number of
 * instructions retired (at most budget), with exact registers, prefixes,
 * latches, pixel queues, RAM and the next prefetched PC. Exit at a normal
 * instruction boundary or use sr_gsu_stop. No re-entry or deferred writes. */
typedef unsigned (*SrGsuRegionHook)(void *context, SrGsu *state, unsigned budget);
/* Serve immutable bytes by physical offset. Generated blocks may defer PC,
 * selector and flag writes until an exit. Use a region hook to inspect the
 * device at a specific instruction boundary. */
typedef uint8_t (*SrGsuRomRead)(void *context, uint32_t physical_offset);
typedef struct SrGsuProgram {
    uint32_t abi, rom_size;
    const char *image_sha256;
    unsigned (*run)(SrGsu *g, unsigned budget);
} SrGsuProgram;

enum {
    SR_GSU_ABI = 1,
    SR_GSU_REQ_ALIGNED_RAM = 1u << 16,
    SR_GSU_Z = 2, SR_GSU_C = 4, SR_GSU_S = 8, SR_GSU_V = 16, SR_GSU_GO = 32,
    SR_GSU_ALT1 = 0x100, SR_GSU_ALT2 = 0x200, SR_GSU_WITH = 0x1000, SR_GSU_IRQ = 0x8000,
    SR_GSU_RAN = 8, SR_GSU_RON = 16
};

typedef enum SrGsuFault {
    SR_GSU_OK, SR_GSU_MISSING_CODE, SR_GSU_CACHE_WRITE, SR_GSU_BAD_BANK,
    SR_GSU_BAD_HOOK
} SrGsuFault;

typedef struct SrGsuPixel {
    uint16_t block;
    uint8_t pending, colors[8];
} SrGsuPixel;

struct SrGsu {
    const SrGsuProgram *program;
    uint8_t *ram;
    uint32_t ram_size;
    SrGsuRomRead read;
    void *context;
    /* pc identifies the prefetched instruction. R15 identifies the next
     * fetch, which can be in a different bank after a delayed jump. */
    uint32_t pc;
    uint16_t r[16], sfr, cbr, ramaddr;
    uint8_t pbr, rombr, rambr, scbr, scmr, colr, por, cfgr, clsr, bramr;
    uint8_t src, dst, romdr;
    bool starting, jump;
    SrGsuPixel pixels[2];
    SrGsuFault fault;
    uint32_t fault_pc;
    uint64_t instructions;
    void (*irq)(void *context, bool asserted);
    void *irq_context;
    SrGsuRegionHook region_hook;
    void *region_context;
    /* Optional: a CPU store into RAM at or after ram_watch (0: none) sets
     * ram_stored. An adapter that knows what the chip leaves there can
     * tell that the CPU changed it. Reset preserves both. */
    uint32_t ram_watch;
    bool ram_stored;
};

/* A board borrows its program, device storage, RAM and ROM reader. Launch
 * schedules work. ROM readers and IRQ callbacks must not re-enter the device.
 * Call step at guest scheduling boundaries, in instruction
 * units. This experimental API makes no master-cycle timing guarantee. */
bool sr_gsu_init(SrGsu *, const SrGsuProgram *, uint8_t *ram, uint32_t ram_size,
                 SrGsuRomRead read, void *context);
bool sr_gsu_attach(struct Cart *, SrGsu *);

/* Optional binding for an attached physical pager. The caller owns the
 * map, disjoint from guest storage, for the lifetime of the attachment.
 * Reinitialize when changing images. No ROM bytes or borrowed cache slots
 * are stored here. Reset preserves the binding. Other readers decline. */
typedef struct SrGsuPagedRom {
    uint32_t bank[0x60];
    uint32_t size;
} SrGsuPagedRom;
bool sr_gsu_bind_paged(SrGsu *g, struct Cart *cart, SrGsuPagedRom *map);
void sr_gsu_reset(SrGsu *);
/* Install after init. Reset retains the binding. Pass NULL to detach. */
void sr_gsu_set_region_hook(SrGsu *, SrGsuRegionHook hook, void *context);
unsigned sr_gsu_step(SrGsu *, unsigned budget);
bool sr_gsu_maps(uint8_t bank, uint16_t addr);
bool sr_gsu_rom_owned(const SrGsu *);
uint8_t sr_gsu_blocked_rom(uint16_t addr);
uint8_t sr_gsu_read(SrGsu *, uint8_t bank, uint16_t addr);
void sr_gsu_write(SrGsu *, uint8_t bank, uint16_t addr, uint8_t data);
const uint8_t *sr_gsu_ram_span(SrGsu *, uint8_t bank, uint16_t addr, uint32_t bytes);

/* Generated code calls these operations directly. */
unsigned sr_gsu_offer_region(SrGsu *, unsigned budget);
void sr_gsu_stop(SrGsu *);
void sr_gsu_latch_rom(SrGsu *);
/* Generated regions only. Require ROMBR < 0x60 through the R14 write.
 * The caller publishes the result in ROMDR before its next operation. */
uint8_t sr_gsu_linear_rom(const SrGsu *);
/* Copy R14+1 through R14+count into private nonaliasing scratch only if
 * the entire sequence of INC latches is already committed to execute.
 * A declined stream changes neither the device nor the destination. */
bool sr_gsu_linear_rom_stream(const SrGsu *, uint8_t *dest, unsigned count);
/* Same range and private scratch as linear_rom_stream, but later latches
 * may be skipped by a side exit. Only resident, unobserved bytes qualify.
 * No page loads or replacement changes. False leaves dest unchanged. */
bool sr_gsu_peek_rom_stream(const SrGsu *, uint8_t *dest, unsigned count);
/* Linear region only. R14 already points to the first byte. GETB into
 * dst (0..13), INC R14 and relatch. Assign the returned word or its low
 * byte to dst immediately, according to the following GETBH operation.
 * MERGE_HIGH instead executes GETBH into its own source, returning its
 * original low byte and the first latch as high byte. Both modes leave
 * the second latch in ROMDR.
 * INC/DEC set S/Z after latching, unlike arithmetic that sets S/Z before
 * writing R14. A first INC/DEC therefore owes an update between reads. */
enum { SR_GSU_PAIR_FINAL_SZ = 1, SR_GSU_PAIR_FIRST_INC_DEC = 2, SR_GSU_PAIR_MERGE_HIGH = 4 };
uint16_t sr_gsu_linear_rom_pair(SrGsu *, unsigned dst, unsigned updates);
void sr_gsu_plot(SrGsu *);
/* Repeat PLOT and increment R1 once per pixel. The caller owns scheduling,
 * access checks, instruction accounting and the LOOP flags. */
void sr_gsu_plot_span(SrGsu *, unsigned count);
/* One uninterrupted, fixed-ink batch. Row i sets R1=x[i], R2=first_y+i,
 * then draws length[i] pixels as above. Both input arrays must remain
 * immutable and disjoint from the board and its RAM until return. */
void sr_gsu_plot_rows(SrGsu *, unsigned first_y, const uint8_t *x,
                      const uint8_t *length, unsigned rows);
uint8_t sr_gsu_rpix(SrGsu *);
void sr_gsu_color(SrGsu *, uint8_t);
void sr_gsu_flush_pixels(SrGsu *);
extern const SrGsuProgram g_sr_gsu_program;

#ifdef __cplusplus
}
#endif
#endif
