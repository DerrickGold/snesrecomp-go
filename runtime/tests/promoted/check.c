/* Run each promoted routine twice from the same random machine, once through
 * its ordinary body, and compare everything the guest or the host can see. */
#include SR_CHECK_HEADER
#include "core/promoted_internal.h"
#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/promoted.h"
#include "snes/cart.h"
#include "common_rtl.c"
#include "runner/runner_internal.h"
#include "snes/dma.h"
#include "snes/snes.h"

#include <execinfo.h>
#include <fcntl.h>
#include <setjmp.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <sys/wait.h>
#include <unistd.h>

extern Snes *g_snes;
extern const uint8 *g_rom;
extern uint8 *g_sram;
extern int g_sram_size;
extern uint8 g_ram[0x20000];
extern uint64_t g_main_cpu_cycles_estimate;
extern bool g_tailcall_context_valid;
extern int g_hle_tail_request_depth;

enum { kSram = 0x8000 };
static unsigned g_limit = 6000; /* blocks an ordinary run may take */
typedef struct Machine {
    CpuState cpu;
    uint8 ram[0x20000], sram[kSram];
    uint8 multiply_a;
    uint16 multiply_result;
    DmaChannel dma[kDmaChannelCount]; /* nothing here writes to it */
} Machine;
typedef struct Outcome {
    Machine machine;
    uint64_t log, cycles;
    unsigned accesses;
    int result, context;
} Outcome;

static uint64_t g_log, g_random;
static unsigned g_accesses, g_ticks;
static jmp_buf g_abandon;

static uint32 next_random(void) {
    g_random ^= g_random << 13;
    g_random ^= g_random >> 7;
    g_random ^= g_random << 17;
    return (uint32)(g_random >> 16);
}
/* The last block the guest is known to have started. */
static uint32 position(void) {
#if SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_FULL
    return g_sr_block_index ? g_sr_block_ring[(g_sr_block_index - 1u) & kRuntimeBlockTraceRingMask] : 0;
#else
    return g_sr_current_guest_block;
#endif
}
static int g_trace;
static long g_stack_at = -1; /* print the C stack at this access, see CHECK_STACK_AT */
static void note(uint32 value) {
    if (g_trace && !sr_promoted_disabled && g_stack_at == (long)g_accesses) {
        void *frames[24];
        backtrace_symbols_fd(frames, backtrace(frames, 24), 2);
    }
    if (g_trace) fprintf(stderr, "  %s access %05x at $%06x\n", sr_promoted_disabled ? "ordinary" : "promoted",
                         (unsigned)value, (unsigned)position());
    g_log = (g_log ^ value) * 0x100000001b3ull;
    ++g_accesses;
}
static void watch(const CpuState *cpu, uint32 pc) {
    uint32 hash = 2166136261u;
    for (unsigned i = 0; i < sizeof g_ram; i++) hash = (hash ^ cpu->ram[i]) * 16777619u;
    fprintf(stderr, "  %s enter $%06x A=%04x X=%04x Y=%04x S=%04x D=%04x DB=%02x PB=%02x M%dX%d N%dV%dZ%dC%d ram=%08x after %u accesses\n",
            sr_promoted_disabled ? "ordinary" : "promoted", (unsigned)pc, cpu->A, cpu->X, cpu->Y, cpu->S, cpu->D,
            cpu->DB, cpu->PB, cpu->m_flag, cpu->x_flag, cpu->_flag_N, cpu->_flag_V, cpu->_flag_Z, cpu->_flag_C, (unsigned)hash, g_accesses);
}
/* Each read depends on the exact sequence of accesses before it. */
static uint32 reply(uint32 reg) {
    note(reg);
    return (uint32)(g_log >> 20) & (g_log >> 60 & 1 ? 0xffffu : 0x8181u);
}
uint8 check_read(uint16 reg);
uint16 check_read_word(uint16 reg);
void check_write(uint16 reg, uint8 value);
void check_write_word(uint16 reg, uint16 value);
/* A callback of the host runs behind a register, however an access got there.
 * The address decides, after every index, pointer, page and wrap. Nothing the
 * compiler says about an instruction matters here, so one it overlooked shows
 * as a difference. Words touch both bytes. */
static void interrupt(CpuState *cpu);
static void host_access(uint32 reg, int write) {
    if (write ? reg == 0x2100u || (reg >= 0x2140u && reg <= 0x2143u) : reg == 0x4210u) interrupt(&g_cpu);
}
/* A write to MDMAEN gets there byte by byte, if a channel it starts does. */
static void start_dma(uint8 channels) {
    static const uint8 offsets[8][4] = {{0, 0, 0, 0}, {0, 1, 0, 1}, {0, 0, 0, 0}, {0, 0, 1, 1},
                                        {0, 1, 2, 3}, {0, 1, 0, 1}, {0, 0, 0, 0}, {0, 0, 1, 1}};
    for (unsigned i = 0; i < kDmaChannelCount; i++) {
        const DmaChannel *const c = &g_snes->dma->channel[i];
        if (!(channels >> i & 1u)) continue;
        uint16 a = c->aAdr;
        for (uint32 left = c->size ? c->size : 0x10000u, n = 0; left; left--, n++) {
            const uint8 b = (uint8)(c->bAdr + offsets[c->mode][n & 3u]);
            const int system = !(c->aBank & 0x40u);
            if (c->fromB ? system && a >= 0x2140u && a <= 0x2143u
                         : (b >= 0x40u && b <= 0x43u) || (system && a == 0x4210u)) {
                interrupt(&g_cpu);
                return;
            }
            if (!c->fixed) a = (uint16)(c->decrement ? a - 1u : a + 1u);
        }
    }
}
uint8 check_read(uint16 reg) { host_access(reg, 0); return (uint8)reply(0x10000u | reg); }
uint16 check_read_word(uint16 reg) { host_access(reg, 0); host_access(reg + 1u, 0); return (uint16)reply(0x20000u | reg); }
static void write_byte(uint32 reg, uint8 value) {
    if (reg == 0x420bu) start_dma(value);
    else host_access(reg, 1);
}
void check_write(uint16 reg, uint8 value) { note(0x30000u | reg); note(value); write_byte(reg, value); }
void check_write_word(uint16 reg, uint16 value) {
    note(0x40000u | reg); note(value);
    write_byte(reg, (uint8)value);
    write_byte(reg + 1u, (uint8)(value >> 8));
}
/* The host can run an interrupt handler inside a poll's wait and inside a
 * read of RDNMI at a known site. It sees every register and pushes them, and
 * the guest has to live with whatever it leaves behind. */
static int g_cleared; /* a tick has cleared the activation stack in this run */
static unsigned g_callbacks; /* the host was called this often in this run */
static void interrupt(CpuState *cpu) {
    ++g_callbacks;
    const uint32 flags = (uint32)(cpu->_flag_N << 7 | cpu->_flag_V << 6 | cpu->m_flag << 5 | cpu->x_flag << 4 |
                                  cpu->_flag_D << 3 | cpu->_flag_I << 2 | cpu->_flag_Z << 1 | cpu->_flag_C);
    const uint16 frame[] = {flags, cpu->A, cpu->X, cpu->Y, cpu->D, cpu->DB};
    note(0x80000u);
    note(position());
    note((uint32)g_main_cpu_cycles_estimate);
    note(cpu->S);
    for (unsigned i = 0; i < sizeof frame / sizeof *frame; i++) note(frame[i]);
    /* SR_CHECK_CALLBACK=read makes it only look, at what is in CpuState. */
    static int only_looks = -1;
    if (only_looks < 0) only_looks = getenv("SR_CHECK_CALLBACK") && !strcmp(getenv("SR_CHECK_CALLBACK"), "read");
    if (only_looks) return;
    /* With the guest's stack on these registers, its own pushes get here. */
    static int inside;
    if (inside) return;
    inside = 1;
    for (unsigned i = 0; i < sizeof frame / sizeof *frame; i++) {
        cpu_write8(cpu, 0, (uint16)(cpu->S - 2u * i), (uint8)(frame[i] >> 8));
        cpu_write8(cpu, 0, (uint16)(cpu->S - 2u * i - 1u), (uint8)frame[i]);
    }
    inside = 0;
    const uint32 dice = (uint32)(g_log >> 13), value = (uint32)(g_log >> 33);
    const uint16 index = cpu->x_flag ? 0xffu : 0xffffu;
    if (!(dice & 3u)) cpu->A = (uint16)value;
    if (!(dice >> 2 & 3u)) cpu->X = (uint16)(value >> 3) & index;
    if (!(dice >> 4 & 3u)) cpu->Y = (uint16)(value >> 5) & index;
    if (!(dice >> 6 & 3u)) {
        cpu->_flag_N = value & 1u;
        cpu->_flag_Z = value >> 1 & 1u;
        cpu->_flag_C = value >> 2 & 1u;
        cpu->_flag_V = value >> 3 & 1u;
    }
    if (!(dice >> 8 & 15u)) cpu->DB = (uint8)(value >> 7);
    if (!(dice >> 12 & 15u)) cpu->D = (uint16)(value >> 9) & 0x1fffu;
    /* Memory is the guest's too: a variable, or what it has on the stack. */
    if (!(dice >> 18 & 3u)) cpu->ram[value & 0x1ffu] = (uint8)(value >> 11);
    if (!(dice >> 20 & 31u)) cpu->ram[(cpu->S + 1u + (value >> 4 & 3u)) & 0x1fffu] = (uint8)(value >> 12);
    /* A port can suspend the game here by its own means. The next tick clears
     * the activation stack, and its handlers fill it with theirs. */
    if (!(dice >> 16 & 3u)) {
        g_cleared = 1;
        WatchdogFrameStart();
        for (unsigned i = 0; i < 16u; i++) {
            g_cpu_entry_s[i] = (uint16)(value + i);
            g_cpu_entry_hrv[i] = i & 1u;
        }
    }
}
static int check_rdnmi(const RtlRdnmiReadContext *context) {
    note(0x90000u | (context->read_site_pc24 & 0xffffu));
    host_access(0x4210u, 0);
    return (int)(g_log >> 20 & 0xffu);
}
/* Someone may have subscribed to events, or asked to be called in front of
 * every block. What they get is logged like everything else. SR_CHECK_OBSERVE
 * names one of these. */
static const struct { const char *name; SrEventMask mask; } kObservers[] = {
    {"blocks", SR_EVENT_MASK_EXECUTION_BLOCK}, {"writes", SR_EVENT_MASK_MEMORY_WRITE},
    {"registers", SR_EVENT_MASK_REGISTER_ACCESS}, {"dispatch", SR_EVENT_MASK_DYNAMIC_DISPATCH},
    {"others", SR_EVENT_MASK_DMA | SR_EVENT_MASK_AUDIO | SR_EVENT_MASK_FRAME | SR_EVENT_MASK_INTERRUPT | SR_EVENT_MASK_ERROR},
    {"checkpoint", 0},
};
static unsigned g_observed; /* events in this run */
void check_event(Snes *snes, SrEventMask mask, SrRunnerEvent *event);
void check_event(Snes *snes, SrEventMask mask, SrRunnerEvent *event) {
    (void)snes;
    ++g_observed;
    note(0xc0000u | (uint32)mask);
    const uint32 all[] = {event->type, event->flags, event->cpu_flags, event->pc24, event->source_pc24, event->register_x, event->stack_pointer};
    for (unsigned i = 0; i < sizeof all / sizeof *all; i++) note(all[i]);
}
void check_memory_event(Snes *snes, SrMemoryRegion region, uint32_t address, uint32_t previous, uint32_t value, uint32_t width);
void check_memory_event(Snes *snes, SrMemoryRegion region, uint32_t address, uint32_t previous, uint32_t value, uint32_t width) {
    (void)snes;
    ++g_observed;
    const uint32 all[] = {0xd0000u, region, address, previous, value, width};
    for (unsigned i = 0; i < sizeof all / sizeof *all; i++) note(all[i]);
}
static void check_checkpoint(CpuState *cpu, uint32_t pc) {
    ++g_observed;
    const uint32 all[] = {0xe0000u, pc, cpu->A, cpu->X, cpu->Y, cpu->S, cpu->D, cpu->DB, cpu->_flag_N, cpu->_flag_V, cpu->_flag_Z, cpu->_flag_C};
    for (unsigned i = 0; i < sizeof all / sizeof *all; i++) note(all[i]);
}
static void unused_frame(void) {}
static int observe(const char *name) {
    static const RtlGameIdentity identity = {.struct_size = RTL_GAME_IDENTITY_V1_SIZE, .game_id = "check", .display_name = "Check", .save_name_prefix = "check"};
    static const RtlGameExecutionApi execution = {
        .struct_size = RTL_GAME_EXECUTION_API_V3_SIZE, .run_frame = unused_frame, .execution_checkpoint = check_checkpoint};
    static const RtlGameModule module = {
        .abi_version = RTL_GAME_MODULE_ABI_VERSION, .struct_size = RTL_GAME_MODULE_V2_SIZE,
        .capabilities = RTL_GAME_MODULE_CAP_IDENTITY | RTL_GAME_MODULE_CAP_EXECUTION, .identity = &identity, .execution = &execution};
    for (unsigned i = 0; i < sizeof kObservers / sizeof *kObservers; i++)
        if (!strcmp(name, kObservers[i].name)) {
            g_sr_runner_event_mask = kObservers[i].mask;
            return kObservers[i].mask || RtlRegisterGame(&module) == SR_RESULT_OK;
        }
    return 0;
}
/* So is the handler of a software interrupt. */
static void check_break(CpuState *cpu) {
    note(0xb0000u);
    interrupt(cpu);
}
void check_poll_wait(CpuState *cpu, uint32 resume, uint32 address, uint32 width);
void check_poll_wait(CpuState *cpu, uint32 resume, uint32 address, uint32 width) {
    /* Like cpu_poll_wait, which only offers a wait on work RAM. */
    const uint32 bank = address >> 16 & 0xffu, offset = address & 0xffffu;
    if (bank == 0x7eu || bank == 0x7fu ? offset + width > 0x10000u
                                       : (bank & 0x7fu) >= 0x40u || offset + width > 0x2000u) return;
    note(0xa0000u | (resume & 0xffffu));
    note(address);
    note(width);
    interrupt(cpu);
}
static int g_phase; /* 1 while the second run is in progress */
/* The first run ended at widths without a decode, or 2: lost its bank, or 3:
 * looked for a caller that a tick had cleared away, or 4: was an endless chain
 * of jumps that the runtime cut off. */
static int g_missing;
RecompReturn check_missing(RecompReturn result) {
    if (!g_phase && !g_missing) g_missing = 1;
    return result;
}
RecompReturn check_unresolved(CpuState *cpu, uint32 site);
RecompReturn check_unresolved(CpuState *cpu, uint32 site) { return check_missing(sr_unresolved_indirect_jump(cpu, site)); }
void check_limit(void);
void check_limit(void) {
    if (!g_phase && !g_missing) g_missing = 4;
}
/* A routine that returns past its caller looks for that on the activation
 * stack. Where a tick cleared it, the ordinary code gets there only if a jump
 * happened to make a new activation since, so there is nothing to compare. */
int check_ancestor(uint16_t return_stack);
int check_ancestor(uint16_t return_stack) {
    if (g_cleared && !g_phase && !g_missing) g_missing = 3;
    return cpu_resolve_ancestor_skip(return_stack);
}
static int g_abandon_reason, g_jumped;

/* Whether the list has an entry. The low bits name a variant as
 * sr_function_enter does. With bit 31 the trace enters it, and with bit 30 it
 * can only end in a BRK or STP. With neither, nothing seems to get there. */
static int listed(uint32 entry) {
    unsigned low = 0, high = sr_promoted_entered_count;
    while (low < high) {
        const unsigned middle = (low + high) / 2u;
        if (sr_promoted_entered[middle] < entry) low = middle + 1u;
        else high = middle;
    }
    return low < sr_promoted_entered_count && sr_promoted_entered[low] == entry;
}
/* Set while an ordinary run that began in a reached variant has only entered
 * reached ones. The first that is not shows a way in that the trace missed.
 * Random data can fake one: it pulls a P with other widths than the code was
 * decoded for, or sends the run into data that ends in a BRK. */
static int g_follow;
static uint32 g_from, g_way[3]; /* variant, block before it and variant before that */
/* PROMOTED_CHECK_SAVE=pc:file writes the machine at the first entry of a
 * routine in the ordinary run. PROMOTED_CHECK_LOAD=file starts every case
 * from one. Together they cut a long failing case short. */
static void save_machine(uint32 pc) {
    static const char *at;
    if (!at && !(at = getenv("PROMOTED_CHECK_SAVE"))) at = "";
    char *end;
    if (!*at || strtoul(at, &end, 16) != pc || *end != ':') return;
    static Machine m;
    m.cpu = g_cpu;
    m.cpu.S = (uint16)(m.cpu.S + 2); /* the case pushes its own return address */
    memcpy(m.ram, g_ram, sizeof m.ram);
    memcpy(m.sram, g_sram, sizeof m.sram);
    m.multiply_a = g_snes->multiplyA;
    m.multiply_result = g_snes->multiplyResult;
    FILE *f = fopen(end + 1, "wb");
    if (!f || fwrite(&m, sizeof m, 1, f) != 1 || fclose(f)) { perror(end + 1); exit(2); }
    at = "";
}
void check_enter(uint32 pc_mx) {
    if (sr_promoted_disabled) save_machine(pc_mx & 0xffffffu);
    if (!g_follow || !sr_promoted_disabled) return;
    if (listed(0x40000000u | pc_mx)) {
        g_follow = 0; /* random data led here, as no program would */
    } else if (listed(pc_mx)) {
        g_follow = 0;
        g_way[0] = pc_mx;
        g_way[1] = position() & 0xffffffu;
        g_way[2] = g_from;
    }
    g_from = pc_mx;
}
void check_widths(int agree) {
    if (!agree) g_follow = 0;
}
static void check_data(CpuState *cpu) {
    (void)cpu;
    g_follow = 0;
    g_way[0] = 0;
}
static void report_way(uint32 start, int mx) {
    if (g_way[0])
        fprintf(stderr, "unreached $%06X M%uX%u entered from $%06X, after $%06X M%uX%u in a run of $%06X M%dX%d\n",
                (unsigned)(g_way[0] & 0xffffffu), (unsigned)(g_way[0] >> 24 & 1u), (unsigned)(g_way[0] >> 25 & 1u), (unsigned)g_way[1],
                (unsigned)(g_way[2] & 0xffffffu), (unsigned)(g_way[2] >> 24 & 1u), (unsigned)(g_way[2] >> 25 & 1u),
                (unsigned)start, mx >> 1, mx & 1);
    g_follow = 0;
    g_way[0] = 0;
}
/* What the fast blocks did, over all cases and workers: ran to their end in a
 * case that came out equal, or went back to the ordinary body, by reason. A
 * name has the PC, and the widths of the ordinary block from bit 24. */
enum { kReasons = 9, kRecords = 1 << 18 };
typedef struct Record {
    uint32 name; /* plus one, so that zero is free */
    uint32 done, back[kReasons];
} Record;
static Record *g_records;
static uint32 g_seen[4096]; /* the blocks this case has finished */
static unsigned g_seen_count;
static Record *record_of(uint32 name) {
    for (uint32 i = name * 2654435761u >> 14;; i = (i + 1u) & (kRecords - 1u)) {
        uint32 none = 0;
        Record *const r = &g_records[i];
        if (__atomic_load_n(&r->name, __ATOMIC_RELAXED) == name + 1u ||
            __atomic_compare_exchange_n(&r->name, &none, name + 1u, 0, __ATOMIC_RELAXED, __ATOMIC_RELAXED) || none == name + 1u)
            return r;
    }
}
void check_block(uint32 name) {
    for (unsigned i = g_seen_count; i-- > 0 && i + 64u > g_seen_count;)
        if (g_seen[i] == name) return;
    if (g_seen_count < sizeof g_seen / sizeof *g_seen) g_seen[g_seen_count++] = name;
}
void check_back(uint32 name, int why) {
    if (why) __atomic_fetch_add(&record_of(name)->back[why], 1u, __ATOMIC_RELAXED);
}
/* PROMOTED_CHECK_PATHS=file names paths through the program, one on each line:
 * a label, then the blocks as PC/widths. Widths is a hexadecimal digit, bit
 * 2M+X for each that counts. PROMOTED_CHECK_PATHS_REPORT=file then says in how
 * many equal cases fast code ran all of these blocks to their end. */
enum { kMostPaths = 4096 };
typedef struct Way {
    char label[96];
    unsigned count;
    uint32 *blocks; /* the address, and the widths from bit 24 */
} Way;
static Way g_ways[kMostPaths];
static unsigned g_way_count;
static uint32 *g_way_cases;
static uint8 *g_finished; /* a byte with a bit for each width, by address */
static int load_ways(const char *path) {
    static char line[65536];
    FILE *const f = fopen(path, "r");
    if (!f) { perror(path); return 0; }
    while (fgets(line, sizeof line, f)) {
        char *save, *word = strtok_r(line, " \n", &save);
        if (!word) continue;
        if (g_way_count == kMostPaths) { fprintf(stderr, "%s names too many paths\n", path); return 0; }
        Way *const w = &g_ways[g_way_count++];
        snprintf(w->label, sizeof w->label, "%s", word);
        while ((word = strtok_r(NULL, " \n", &save))) {
            char *end;
            const uint32 pc = (uint32)strtoul(word, &end, 16), widths = *end == '/' ? (uint32)strtoul(end + 1, &end, 16) : 15u;
            if (*end || pc > 0xffffffu || !widths || widths > 15u) { fprintf(stderr, "%s: bad block %s\n", path, word); return 0; }
            w->blocks = realloc(w->blocks, (w->count + 1u) * sizeof *w->blocks);
            if (!w->blocks) return 0;
            w->blocks[w->count++] = widths << 24 | pc;
        }
        if (!w->count) { fprintf(stderr, "%s: %s has no blocks\n", path, w->label); return 0; }
    }
    fclose(f);
    g_way_cases = mmap(NULL, kMostPaths * sizeof *g_way_cases, PROT_READ | PROT_WRITE, MAP_SHARED | MAP_ANON, -1, 0);
    g_finished = calloc(1u << 24, 1);
    return g_way_cases != MAP_FAILED && g_finished;
}
static void keep_ways(void) {
    if (!g_way_count) return;
    for (unsigned i = 0; i < g_seen_count; i++) g_finished[g_seen[i] & 0xffffffu] |= (uint8)(1u << (g_seen[i] >> 24 & 3u));
    for (unsigned i = 0; i < g_way_count; i++) {
        const Way *const w = &g_ways[i];
        unsigned n = 0;
        while (n < w->count && g_finished[w->blocks[n] & 0xffffffu] & w->blocks[n] >> 24) n++;
        if (n == w->count) __atomic_fetch_add(&g_way_cases[i], 1u, __ATOMIC_RELAXED);
    }
    for (unsigned i = 0; i < g_seen_count; i++) g_finished[g_seen[i] & 0xffffffu] = 0;
}
static int write_ways(const char *path) {
    FILE *const f = fopen(path, "w");
    if (!f) { perror(path); return 0; }
    fprintf(f, "path,blocks,equal_cases\n");
    for (unsigned i = 0; i < g_way_count; i++) fprintf(f, "%s,%u,%u\n", g_ways[i].label, g_ways[i].count, (unsigned)g_way_cases[i]);
    return !fclose(f);
}
static void keep_blocks(void) {
    for (unsigned i = 0; i < g_seen_count; i++) {
        unsigned j = 0;
        while (j < i && g_seen[j] != g_seen[i]) j++;
        if (j == i) __atomic_fetch_add(&record_of(g_seen[i])->done, 1u, __ATOMIC_RELAXED);
    }
    keep_ways();
}
#if SNESRECOMP_COMPACT_SHIPPING
static const char kOutput[] = "compact";
#else
static const char kOutput[] = "ordinary";
#endif
static void write_blocks(const char *path) {
    static const char *const names[kReasons] = {"", "register", "bank", "page", "index", "table", "stack", "ordinary", "machine"};
    FILE *const f = fopen(path, "w");
    if (!f) { perror(path); exit(2); }
    fprintf(f, "pc,m,x,finished_in_equal_cases");
    for (int why = 1; why < kReasons; why++) fprintf(f, ",back_%s", names[why]);
    fprintf(f, "\n");
    for (unsigned i = 0; i < kRecords; i++) {
        const Record *const r = &g_records[i];
        if (!r->name) continue;
        const uint32 name = r->name - 1u;
        fprintf(f, "%06X,%u,%u,%u", (unsigned)(name & 0xffffffu), (unsigned)(name >> 25 & 1u), (unsigned)(name >> 24 & 1u), (unsigned)r->done);
        for (int why = 1; why < kReasons; why++) fprintf(f, ",%u", (unsigned)r->back[why]);
        fprintf(f, "\n");
    }
    fclose(f);
}

static int g_block_log = -1;
void check_tick(void) {
    /* PB names the bank of the code that runs. An ordinary run in which it
     * does not returned with an RTL from a plain JSR, as no program does, and
     * nothing restored it. What follows depends on a bank that cannot be. */
    if (!g_phase && (g_cpu.PB ^ position() >> 16) & 0x7fu) g_missing = 2;
    if (g_trace && g_block_log < 0) g_block_log = getenv("PROMOTED_CHECK_BLOCKS") != NULL || g_trace > 1;
    if (g_trace && g_block_log > 0)
        fprintf(stderr, "  %s tick %u at $%06x A=%04x X=%04x Y=%04x S=%04x D=%04x DB=%02x mx=%u%u nvzc=%u%u%u%u\n",
                sr_promoted_disabled ? "ordinary" : "promoted", g_ticks, (unsigned)position(),
                g_cpu.A, g_cpu.X, g_cpu.Y, g_cpu.S, g_cpu.D, g_cpu.DB, g_cpu.m_flag, g_cpu.x_flag,
                g_cpu._flag_N, g_cpu._flag_V, g_cpu._flag_Z, g_cpu._flag_C);
    /* Blocks do not count alike in both, so the candidate may take longer. */
    if (++g_ticks > (sr_promoted_disabled ? g_limit : 2 * g_limit)) {
        g_abandon_reason = 1;
        longjmp(g_abandon, 1);
    }
}
/* Generated hook stubs call this when a replacement would run: the case is
 * abandoned, or fails if only the promoted run reached it. */
void promoted_check_abandon(void);
void promoted_check_abandon(void) {
    if (g_trace) fprintf(stderr, "  %s abandons at a hook, block $%06x\n",
                         sr_promoted_disabled ? "ordinary" : "promoted", (unsigned)position());
    g_abandon_reason = 2;
    longjmp(g_abandon, 1);
}

/* A DSP-1 board answers $00-$1F/$80-$9F:$6000-$7FFF with the same logged
 * pseudo-device as the I/O registers: data port 5xxxx, status port 6xxxx. */
#include "snes/dsp1.h"
static uint8_t chk_dsp_read(Dsp1 *dsp, bool status) { (void)dsp; return (uint8_t)reply(status ? 0x60000u : 0x50000u); }
static void chk_dsp_write(Dsp1 *dsp, bool status, uint8_t value) { (void)dsp; note(status ? 0x70000u : 0x58000u); note(value); }
static void chk_dsp_free(Dsp1 *dsp) { (void)dsp; }
static void chk_dsp_reset(Dsp1 *dsp) { (void)dsp; }
static const Dsp1Ops kDspOps = {.free = chk_dsp_free, .reset = chk_dsp_reset, .read = chk_dsp_read, .write = chk_dsp_write};

/* A promoted loop does not count blocks, so time ends what ticks cannot. The
 * process is replaced after the case. */
static void on_alarm(int signal) {
    (void)signal;
    g_abandon_reason = 3;
    longjmp(g_abandon, 1);
}

/* PROMOTED_CHECK_RAM=file has work RAM of the running game, one image of 128
 * KiB after the other. Half of the machines then start from one of them, with
 * a few bytes changed. Routines find lists and objects there that random
 * memory never has. */
static uint8 *g_images;
static unsigned g_image_count;
static int load_images(const char *path) {
    FILE *const f = fopen(path, "rb");
    if (!f) { perror(path); return 0; }
    fseek(f, 0, SEEK_END);
    const long size = ftell(f);
    rewind(f);
    g_image_count = (unsigned)(size / 0x20000);
    g_images = malloc((size_t)size + 1u);
    const int ok = g_images && g_image_count && fread(g_images, 1, (size_t)size, f) == (size_t)size;
    fclose(f);
    if (!ok) fprintf(stderr, "%s has no image of work RAM\n", path);
    return ok;
}

static void randomize(Machine *m, const DispatchEntry *row, unsigned mx, unsigned trial) {
    memset(&m->cpu, 0, sizeof m->cpu);
    /* Small values end loops and keep pointers plausible. */
    const uint32 style = next_random();
    for (unsigned i = 0; i < sizeof m->ram; i += 4) {
        uint32 v = next_random();
        if (style & 1) v &= 0x0f0f0f0fu;
        if ((style & 6) == 6) v &= 0x01030001u;
        memcpy(m->ram + i, &v, 4);
    }
    const int recorded = g_image_count && (style >> 5 & 1u);
    if (recorded) {
        memcpy(m->ram, g_images + 0x20000u * (next_random() % g_image_count), sizeof m->ram);
        for (unsigned n = next_random() % 24u; n--;) m->ram[next_random() & (next_random() & 1u ? 0x1fffu : 0x1ffffu)] = (uint8)next_random();
    }
    for (unsigned i = 0; i < sizeof m->sram; i++) m->sram[i] = (uint8)next_random();
    /* Pointers and indexes do not get to a register with a callback by chance. */
    static const uint16 registers[] = {0x2100, 0x2140, 0x2143, 0x4210, 0x420b, 0x2100, 0x2142, 0x420f};
    const int near_registers = !recorded && !(style >> 3 & 3u);
    if (near_registers)
        for (unsigned i = 0; i < 0x400; i += 2) {
            const uint32 v = next_random();
            const uint16 at = (uint16)(registers[v & 7u] - (v >> 3 & 1u) * (v >> 4 & 31u));
            if ((v >> 12 & 3u) == 0) { m->ram[i] = (uint8)at; m->ram[i + 1u] = (uint8)(at >> 8); }
            else if ((v >> 12 & 7u) == 1u) m->ram[i] = v >> 16 & 1u ? 0x80 : 0x00; /* a bank */
        }
    CpuState *c = &m->cpu;
    uint32 shape = next_random();
    /* A running game mostly has D at zero and DB where its program is. */
    if (recorded && next_random() & 3u) shape |= 0x730u;
    const uint32 limit = shape & 1 ? 0xffffu : shape & 2 ? 0x1ffu : 0x3eu;
    c->A = (uint16)(next_random() & limit);
    c->X = (uint16)(next_random() & limit);
    c->Y = (uint16)(next_random() & limit);
    if (shape & 4) { c->X &= 0xfffeu; c->Y &= 0xfffeu; }
    if (near_registers && !(shape >> 16 & 1u)) {
        const uint32 v = next_random();
        c->X = (uint16)(registers[v & 7u] - (v >> 3 & 31u));
        if (v >> 8 & 1u) c->Y = (uint16)(registers[v >> 9 & 7u] - (v >> 12 & 31u));
        if (!(v >> 17 & 3u)) c->D = registers[v >> 19 & 7u] & 0xff00u;
    }
    c->m_flag = (uint8)(mx >> 1);
    c->x_flag = (uint8)(mx & 1);
    if (c->x_flag) { c->X &= 0xff; c->Y &= 0xff; }
    c->S = (uint16)(0x400u + next_random() % 0x1a00u);
    c->D = (uint16)(shape & 0x30 ? 0 : shape & 0x40 ? next_random() & 0x1ffeu : next_random());
    /* Programs also run from the fast mirror of a bank. */
    c->PB = (uint8)(row->pc24 >> 16);
    if ((c->PB & 0x7f) < 0x40 && shape & 0x800) c->PB ^= 0x80;
    static const uint8 banks[] = {0x00, 0x80, 0x7e, 0x7f, 0x01, 0xc0};
    c->DB = shape & 0x700 ? (uint8)(row->pc24 >> 16) ^ (shape & 0x1000 ? c->PB ^ row->pc24 >> 16 : 0) : banks[next_random() % sizeof banks];
    c->_flag_N = next_random() & 1;
    c->_flag_Z = next_random() & 1;
    c->_flag_C = next_random() & 1;
    c->_flag_V = next_random() & 1;
    c->_flag_I = next_random() & 1;
    c->_flag_D = trial % 16 == 15;
    /* SR_CHECK_EMULATION=n puts every nth case in emulation mode. */
    static int emulation = -1;
    if (emulation < 0) emulation = getenv("SR_CHECK_EMULATION") ? atoi(getenv("SR_CHECK_EMULATION")) : 0;
    if (emulation && trial % (unsigned)emulation == 0 && c->m_flag && c->x_flag) {
        c->emulation = 1;
        c->S = (uint16)(0x100u | (c->S & 0xffu));
    }
    cpu_mirrors_to_p(c);
    m->multiply_a = (uint8)next_random();
    m->multiply_result = (uint16)next_random();
    for (unsigned i = 0; i < kDmaChannelCount; i++) {
        static const uint8 ports[] = {0x18, 0x22, 0x04, 0x80, 0x18, 0x3f, 0x40, 0x43}, sides[] = {0x00, 0x7e, 0xc1, 0x80};
        static const uint16 from[] = {0x8000, 0x0200, 0x1ff8, 0xfff8, 0x2138, 0x4208, 0x420f, 0x9000};
        const uint32 pick = next_random(), size = next_random();
        m->dma[i] = (DmaChannel){.bAdr = ports[pick & 7u], .aBank = sides[pick >> 3 & 3u], .aAdr = (uint16)(from[pick >> 5 & 7u] + (pick >> 8 & 7u)),
                                 .size = (uint16)(size & 31u ? size >> 8 & 0x3fu : size >> 8), .mode = pick >> 11 & 7u,
                                 .fixed = !(pick >> 14 & 3u), .decrement = !(pick >> 16 & 3u), .fromB = !(pick >> 18 & 3u)};
    }
}

static void load_machine(const Machine *m) {
    g_cleared = 0;
    g_callbacks = g_observed = 0;
    g_cpu = m->cpu;
    g_cpu.ram = g_ram;
    memcpy(g_ram, m->ram, sizeof m->ram);
    memcpy(g_sram, m->sram, sizeof m->sram);
    g_snes->multiplyA = m->multiply_a;
    g_snes->multiplyResult = m->multiply_result;
    memcpy(g_snes->dma->channel, m->dma, sizeof m->dma);
    g_log = 0xcbf29ce484222325ull;
    g_accesses = g_ticks = 0;
    g_main_cpu_cycles_estimate = 0;
    /* The first report of a missing body reads guest code to describe it. */
    cpu_dispatch_diagnostic_reset();
    /* A one-shot tail-call context left by the previous run would change the
     * entry of the next generated function. Both runs start without one. */
    (void)cpu_take_tailcall_return_context(NULL, NULL);
}

/* Enter like a JSR or JSL from the same bank. */
static void run(const DispatchEntry *row, unsigned mx, int is_long, int candidate, Outcome *out) {
    CpuState *cpu = &g_cpu;
    CpuReturnScope scope;
    const uint16 top = cpu->S;
    const uint8 pb = cpu->PB, bytes = (uint8)(2 + is_long);
    sr_promoted_disabled = !candidate;
    if (is_long) { cpu_write8(cpu, 0, cpu->S, pb); --cpu->S; }
    cpu_write8(cpu, 0, cpu->S, 0x12); --cpu->S;
    cpu_write8(cpu, 0, cpu->S, 0x34); --cpu->S;
    cpu->host_return_valid = 1;
    cpu_return_scope_begin(&scope, cpu, (uint32)pb << 16 | 0x1235u, 0x1fff, bytes);
    const RecompReturn result = sr_dispatch_variant(row, mx)(cpu);
    if (g_trace > 1) fprintf(stderr, "  returned %d with PB=%02x S=%04x, long %d\n", (int)result, cpu->PB, cpu->S, is_long);
    out->result = is_long ? sr_call_leave_long(cpu, &scope, result, top, pb)
                          : sr_call_leave(cpu, &scope, result, top);
    cpu_mirrors_to_p(cpu);
    out->machine.cpu = *cpu;
    memcpy(out->machine.ram, g_ram, sizeof g_ram);
    memcpy(out->machine.sram, g_sram, kSram);
    out->machine.multiply_a = g_snes->multiplyA;
    out->machine.multiply_result = g_snes->multiplyResult;
    out->log = g_log;
    out->accesses = g_accesses;
    out->cycles = g_main_cpu_cycles_estimate;
    out->context = g_tailcall_context_valid;
    if (g_trace) fprintf(stderr, "  after %s run: result %d, stack_top %d, return_scope %p, tailcall %06x, context %d, hle depth %d\n",
                         candidate ? "promoted" : "ordinary", out->result, g_recomp_stack_top,
                         (void *)g_cpu_return_scope, (unsigned)g_tailcall_pc24, (int)g_tailcall_context_valid, g_hle_tail_request_depth);
}

static int differs(const Outcome *a, const Outcome *b, int framed, char *why, size_t size) {
    const CpuState *x = &a->machine.cpu, *y = &b->machine.cpu;
#define FIELD(name) if (x->name != y->name) { \
        snprintf(why, size, #name " %04x, promoted %04x", (unsigned)x->name, (unsigned)y->name); return 1; }
    if (a->result != b->result) {
        snprintf(why, size, "result %d, promoted %d", a->result, b->result);
        return 1;
    }
    for (unsigned i = 0; i < sizeof a->machine.ram; i++)
        if (a->machine.ram[i] != b->machine.ram[i]) {
            snprintf(why, size, "ram %05x %02x, promoted %02x", i, a->machine.ram[i], b->machine.ram[i]);
            return 1;
        }
    if (a->log != b->log || a->accesses != b->accesses) {
        snprintf(why, size, "bus log, %u and %u accesses", a->accesses, b->accesses);
        return 1;
    }
    FIELD(A) FIELD(X) FIELD(Y) FIELD(S) FIELD(D) FIELD(DB) FIELD(m_flag) FIELD(x_flag)
    FIELD(_flag_N) FIELD(_flag_Z) FIELD(_flag_C) FIELD(_flag_I) FIELD(_flag_D)
    /* RTL over a JSR frame has no caller to restore PB. */
    if (framed) { FIELD(PB) }
    FIELD(_flag_V) FIELD(P)
    if (memcmp(a->machine.sram, b->machine.sram, kSram)) { snprintf(why, size, "save RAM"); return 1; }
    if (a->machine.multiply_a != b->machine.multiply_a ||
        a->machine.multiply_result != b->machine.multiply_result) { snprintf(why, size, "multiplier"); return 1; }
    if (a->cycles != b->cycles) { snprintf(why, size, "cycle estimate"); return 1; }
    if (a->context != b->context) {
        snprintf(why, size, "tail-call context %d, promoted %d", a->context, b->context);
        return 1;
    }
    return 0;
}

static void run(const DispatchEntry *row, unsigned mx, int is_long, int candidate, Outcome *out);
static int differs(const Outcome *a, const Outcome *b, int framed, char *why, size_t size);
static Machine g_machine;

/* PROMOTED_CHECK_ONLY=pc,pc,... runs the cases of these routines alone. With
 * them PROMOTED_CHECK_TICKS=n can give long loops the time to end. */
static int wanted(uint32 pc) {
    static const char *list;
    if (!list && !(list = getenv("PROMOTED_CHECK_ONLY"))) list = "";
    if (!*list) return 1;
    for (const char *at = list; *at;) {
        char *end;
        if (strtoul(at, &end, 16) == pc) return 1;
        at = *end ? end + 1 : end;
    }
    return 0;
}

/* The case's machine, from its number alone. */
static const DispatchEntry *prepare(unsigned long long n, unsigned trials, uint64_t seed, unsigned *mx, int *is_long) {
    const DispatchEntry *row = &g_dispatch_table[(unsigned)(n / trials / 4)];
    *mx = (unsigned)(n / trials % 4);
    if (!sr_dispatch_variant(row, *mx) || !wanted(row->pc24)) return NULL;
    g_random = (seed ^ (n * 0x9e3779b97f4a7c15ull)) | 1;
    for (int i = 0; i < 4; i++) (void)next_random();
    randomize(&g_machine, row, *mx, (unsigned)(n % trials));
    *is_long = next_random() & 1;
    const char *from = getenv("PROMOTED_CHECK_LOAD");
    if (from) {
        FILE *f = fopen(from, "rb");
        if (!f || fread(&g_machine, sizeof g_machine, 1, f) != 1) { perror(from); exit(2); }
        fclose(f);
        *is_long = 0;
    }
    return row;
}

/* How a case ends, exactly one for each. Only the first two compare the bodies. */
enum {
    kEqual, kFailed,
    /* The ordinary run did what no program does, and then differed: it went to
     * code without a decode, lost its bank, looked for callers that a tick had
     * cleared, or jumped on and on until the runtime cut it off. */
    kNoDecode, kLostBank, kLostCallers, kEndlessJumps,
    /* The ordinary run did not come back to the caller: it returned to another
     * place, or did not end in its time, or got to a hook nobody implements. */
    kElsewhere, kTooManyBlocks, kTooLong, kAtHook,
    kEndings
};
/* What ran in an equal case: the tested fast body to its end, the same until it
 * handed a block back, only others below it because its entry check refused or
 * because it has no fast body, or no fast code at all. */
enum { kWhole, kHandedBack, kOnlyBelow, kNoFastCode, kPaths };
static const char *const kEndingNames[kEndings] = {"equal", "failed", "no_decode", "lost_bank", "lost_callers",
                                                   "endless_jumps", "elsewhere", "too_many_blocks", "too_long", "at_hook"};
static const char *const kPathNames[kPaths] = {"whole", "handed_back", "only_below", "no_fast_code"};
typedef struct Case {
    unsigned variant; /* four times the row, plus the widths */
    int ending, path;
    unsigned callbacks, observed; /* in the ordinary run */
} Case;
typedef struct Sums {
    unsigned long long endings[kEndings], paths[kPaths], callbacks, observed;
} Sums;
static void count(Sums *sums, const Case *c) {
    ++sums->endings[c->ending];
    sums->callbacks += c->callbacks;
    sums->observed += c->observed;
    if (c->ending == kEqual) ++sums->paths[c->path];
}

static Outcome g_ordinary, g_promoted;

/* One worker runs cases until one leaves the runtime's state unbalanced. */
static int worker(unsigned long long first, unsigned long long last, unsigned long long stride,
                  unsigned trials, uint64_t seed, int verbose, int pipe_fd) {
    for (unsigned long long n = first; n < last; n += stride) {
        unsigned mx;
        int is_long;
        const DispatchEntry *row = prepare(n, trials, seed, &mx, &is_long);
        if (!row) continue;
        Case c = {.variant = (unsigned)(n / trials)};
        g_phase = g_missing = 0;
        g_seen_count = 0;
        if (setjmp(g_abandon)) {
            g_jumped = 1;
            report_way(row->pc24, mx);
            if (!g_phase) {
                c.ending = g_abandon_reason == 2 ? kAtHook : g_abandon_reason == 3 ? kTooLong : kTooManyBlocks;
            } else if (g_missing) {
                c.ending = kNoDecode + g_missing - 1;
            } else {
                c.ending = kFailed;
                fprintf(stderr, "$%06X M%dX%d case %llu: promoted run abandoned (%s), ordinary finished\n",
                        (unsigned)row->pc24, mx >> 1, mx & 1, n, g_abandon_reason == 2 ? "hook" : g_abandon_reason == 3 ? "time" : "ticks");
            }
        } else {
            memset(&g_sr_promoted_stats, 0, sizeof g_sr_promoted_stats);
            load_machine(&g_machine);
            g_from = row->pc24 | (uint32)(mx >> 1 | (mx & 1u) << 1) << 24;
            g_follow = listed(0x80000000u | g_from);
            run(row, mx, is_long, !!getenv("SR_CHECK_CANDIDATE_FIRST"), &g_ordinary);
            c.callbacks = g_callbacks;
            c.observed = g_observed;
            report_way(row->pc24, mx);
            if (g_ordinary.result != -1) {
                c.ending = kElsewhere;
            } else {
                char why[128];
                g_ticks = g_seen_count = 0;
                memset(&g_sr_promoted_stats, 0, sizeof g_sr_promoted_stats);
                load_machine(&g_machine);
                g_phase = 1;
                /* PROMOTED_CHECK_TWICE=1 runs the ordinary body again instead:
                 * any difference then comes from state outside the machine. */
                run(row, mx, is_long, !getenv("PROMOTED_CHECK_TWICE"), &g_promoted);
                g_phase = 0;
                const SrPromotedStats *const did = &g_sr_promoted_stats;
                const int framed = !!(did->first_flags & SR_PROMOTED_LONG) == is_long;
                if (differs(&g_ordinary, &g_promoted, framed, why, sizeof why)) {
                    c.ending = g_missing ? kNoDecode + g_missing - 1 : kFailed;
                    fprintf(stderr, "%s%s$%06X M%dX%d case %llu: %s\n", g_missing ? kEndingNames[c.ending] : "", g_missing ? " " : "",
                            (unsigned)row->pc24, mx >> 1, mx & 1, n, why);
                    if (verbose) fprintf(stderr, "  entry A=%04x X=%04x Y=%04x S=%04x D=%04x DB=%02x P=%02x entered=%llu stopped=%llu chains=%llu\n",
                        g_machine.cpu.A, g_machine.cpu.X, g_machine.cpu.Y, g_machine.cpu.S, g_machine.cpu.D,
                        g_machine.cpu.DB, g_machine.cpu.P, did->entered, did->stopped, did->chains);
                } else {
                    c.ending = kEqual;
                    c.path = did->first_whole ? kWhole : did->first_ran ? kHandedBack : did->entered ? kOnlyBelow : kNoFastCode;
                    keep_blocks();
                }
            }
        }
        if (write(pipe_fd, &c, sizeof c) != sizeof c) return 2;
        if (c.ending != kEqual) return 100; /* the parent restarts from a clean copy */
    }
    return 0;
}

int main(int argc, char **argv) {
    if (argc < 2) {
        fprintf(stderr, "usage: promoted_check ROM [trials=64] [seed=1] [jobs=8] [case]\n");
        return 2;
    }
    const unsigned trials = argc > 2 ? (unsigned)atoi(argv[2]) : 64;
    const uint64_t seed = argc > 3 ? strtoull(argv[3], NULL, 0) : 1;
    const int jobs = argc > 4 ? atoi(argv[4]) : 8;
    if (getenv("PROMOTED_CHECK_TICKS")) g_limit = (unsigned)strtoul(getenv("PROMOTED_CHECK_TICKS"), NULL, 0);
    const unsigned seconds = 10u + g_limit / 50000u; /* for a loop inside a block */
    FILE *f = fopen(argv[1], "rb");
    if (!f) { perror(argv[1]); return 2; }
    static uint8 rom[0x800000];
    const size_t size = fread(rom, 1, sizeof rom, f);
    fclose(f);
    static Snes snes;
    static Dma dma;
    static Cart cart;
    static uint8 sram[kSram];
    cart.type = SR_CHECK_MAPPING;
    cart.rom = rom;
    cart.romSize = (uint32)size;
    snes.cart = &cart;
    snes.dma = &dma;
#ifdef SR_CHECK_DSP1
    static char dsp_token;
    cart.chip = SR_CART_CHIP_DSP1;
    cart.dsp1 = (Dsp1 *)(void *)&dsp_token;
    cart.dsp1_ops = &kDspOps;
#endif
    if (getenv("PROMOTED_CHECK_RAM") && !load_images(getenv("PROMOTED_CHECK_RAM"))) return 2;
    if (getenv("PROMOTED_CHECK_PATHS") && !load_ways(getenv("PROMOTED_CHECK_PATHS"))) return 2;
    if (getenv("SR_CHECK_OBSERVE") && !observe(getenv("SR_CHECK_OBSERVE"))) {
        fprintf(stderr, "SR_CHECK_OBSERVE names no observer\n");
        return 2;
    }
    g_snes = &snes;
    g_snes_rdnmi_read_hook = check_rdnmi;
    g_cpu_brk_hook = SR_PROMOTED_SOFTWARE_INTERRUPTS & 1 ? check_break : check_data;
    if (SR_PROMOTED_SOFTWARE_INTERRUPTS & 2) g_cpu_cop_hook = check_break;
    g_rom = rom;
    g_sram = sram;
    g_sram_size = kSram;
    const unsigned long long total = (unsigned long long)g_dispatch_table_count * 4 * trials;
    g_records = mmap(NULL, kRecords * sizeof *g_records, PROT_READ | PROT_WRITE, MAP_SHARED | MAP_ANON, -1, 0);
    if (g_records == MAP_FAILED) { perror("mmap"); return 2; }
    if (argc > 7) {
        /* One process through a range, as a worker would run it. */
        const unsigned long long first = strtoull(argv[5], NULL, 0), last = strtoull(argv[6], NULL, 0);
        signal(SIGALRM, on_alarm);
        for (unsigned long long n = first; n < last; n += strtoull(argv[7], NULL, 0)) {
            alarm(seconds);
            if (getenv("SR_CHECK_VERBOSE"))
                fprintf(stderr, "case %llu stack %d scope %p\n", n, g_recomp_stack_top, (void *)g_cpu_return_scope);
            worker(n, n + 1, 1, trials, seed, 1, open("/dev/null", 1));
        }
        return 0;
    }
    if (argc > 5) {
        g_trace = getenv("SR_CHECK_TRACE") ? atoi(getenv("SR_CHECK_TRACE")) : 1;
        if (g_trace) sr_promoted_watch = watch;
        if (getenv("CHECK_STACK_AT")) g_stack_at = atol(getenv("CHECK_STACK_AT"));
        const unsigned long long n = strtoull(argv[5], NULL, 0);
        return worker(n, n + 1, 1, trials, seed, 1, open("/dev/null", 1));
    }
    int pipes[2];
    if (pipe(pipes)) return 2;
    for (int j = 0; j < jobs; j++) {
        if (fork() == 0) {
            close(pipes[0]);
            /* Supervisor: restart a clean child at the case after each stop. */
            unsigned long long *at = malloc(sizeof *at);
            *at = (unsigned long long)j;
            while (*at < total) {
                int progress[2];
                if (pipe(progress)) _exit(2);
                const pid_t child = fork();
                if (child == 0) {
                    close(progress[0]);
                    signal(SIGALRM, on_alarm);
                                for (unsigned long long n = *at; n < total; n += (unsigned long long)jobs) {
                        alarm(seconds);
                        const int code = worker(n, n + 1, 1, trials, seed, 1, pipes[1]);
                        const unsigned long long next = n + (unsigned long long)jobs;
                        if (write(progress[1], &next, sizeof next) < 0) _exit(2);
                        (void)code;
                        /* A case that left activations or a return scope behind
                         * would change the next one: start that clean too. */
                        if (g_jumped || g_ordinary.result != -1 || g_ticks > g_limit || g_recomp_stack_top || g_cpu_return_scope) _exit(0);
                    }
                    _exit(0);
                }
                close(progress[1]);
                unsigned long long seen = *at;
                while (read(progress[0], &seen, sizeof seen) == (ssize_t)sizeof seen) *at = seen;
                close(progress[0]);
                int status = 0;
                waitpid(child, &status, 0);
                if (WIFSIGNALED(status)) {
                    const unsigned long long n = *at;
                    fprintf(stderr, "$%06X M%dX%d case %llu: signal %d\n",
                        (unsigned)g_dispatch_table[n / trials / 4].pc24, (int)(n / trials % 4) >> 1,
                        (int)(n / trials % 4) & 1, n, WTERMSIG(status));
                    const Case c = {.variant = (unsigned)(n / trials), .ending = kFailed};
                    if (write(pipes[1], &c, sizeof c) < 0) _exit(2);
                    *at += (unsigned long long)jobs;
                }
            }
            _exit(0);
        }
    }
    close(pipes[1]);
    Sums sum = {0};
    Case c;
    /* PROMOTED_CHECK_REPORT=file lists the cases of every variant, and
     * PROMOTED_CHECK_COVERAGE=file what each fast block did in them. */
    const char *const report = getenv("PROMOTED_CHECK_REPORT"), *const coverage = getenv("PROMOTED_CHECK_COVERAGE");
    Sums *const each = calloc((size_t)g_dispatch_table_count * 4, sizeof *each);
    if (!each) return 2;
    while (read(pipes[0], &c, sizeof c) == (ssize_t)sizeof c) {
        count(&sum, &c);
        count(&each[c.variant], &c);
    }
    while (wait(NULL) > 0) {}
    if (report) {
        FILE *const list = fopen(report, "w");
        if (!list) { perror(report); return 2; }
        fprintf(list, "pc,m,x");
        for (int i = 0; i < kEndings; i++) fprintf(list, ",%s", kEndingNames[i]);
        for (int i = 0; i < kPaths; i++) fprintf(list, ",%s", kPathNames[i]);
        fprintf(list, ",callbacks\n");
        for (unsigned v = 0; v < (unsigned)g_dispatch_table_count * 4; v++) {
            unsigned long long cases = 0;
            for (int i = 0; i < kEndings; i++) cases += each[v].endings[i];
            if (!cases) continue;
            fprintf(list, "%06X,%u,%u", (unsigned)g_dispatch_table[v / 4].pc24, v >> 1 & 1u, v & 1u);
            for (int i = 0; i < kEndings; i++) fprintf(list, ",%llu", each[v].endings[i]);
            for (int i = 0; i < kPaths; i++) fprintf(list, ",%llu", each[v].paths[i]);
            fprintf(list, ",%llu\n", each[v].callbacks);
        }
        fclose(list);
    }
    if (coverage) write_blocks(coverage);
    if (getenv("PROMOTED_CHECK_PATHS_REPORT") && !write_ways(getenv("PROMOTED_CHECK_PATHS_REPORT"))) return 2;
    printf("seed %llu, %u machines for each variant, %s output, callbacks that %s, observer %s\n", (unsigned long long)seed, trials,
           kOutput,
           getenv("SR_CHECK_CALLBACK") ? getenv("SR_CHECK_CALLBACK") : "change", getenv("SR_CHECK_OBSERVE") ? getenv("SR_CHECK_OBSERVE") : "none");
    for (int i = 0; i < kEndings; i++) printf("%s%s %llu", i ? ", " : "", kEndingNames[i], sum.endings[i]);
    printf("; of the equal ones:");
    for (int i = 0; i < kPaths; i++) printf("%s %s %llu", i ? "," : "", kPathNames[i], sum.paths[i]);
    printf("; callbacks %llu, observed %llu\n", sum.callbacks, sum.observed);
    return sum.endings[kFailed] != 0;
}
