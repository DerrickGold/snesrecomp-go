#include "snesrecomp/game/bootstrap.h"
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/cpu.h"
#include "paired_tail_internal.h"
#include "runner_internal.h"
#include "../src/snes/snes.h"
#include "../src/snes/cart.h"
#include "../src/snes/cart_map.h"

#include <stdio.h>
#include <string.h>

uint8 g_ram[kSnesWramSize];
CpuReturnScope *g_cpu_return_scope, *g_cpu_owned_unwind_scope;
int g_recomp_stack_top;
static uint8 rom[0x100000];
const uint8 *g_rom = rom;  /* reads above $8000 index the image directly */
static uint8 save_ram[0x8000];
uint8 *g_sram = save_ram;
int g_sram_size = sizeof(save_ram);
uint64_t g_main_cpu_cycles_estimate;
uint64_t g_apu_pace_cycles_estimate;
int snes_frame_counter;
Snes *g_snes;
SrEventMask g_sr_runner_event_mask;
const char *g_last_recomp_func = "cpu-test";
uint32_t g_sr_block_ring[kRuntimeBlockTraceRingCapacity];
unsigned g_sr_block_index;
uint32_t g_tailcall_pc24;
uint16_t g_tailcall_miss_s;
uint32_t g_tailcall_src24;
PairedTailDriver *g_sr_paired_tail_owner;
/* Every shipping dispatcher checks pending continuation transport,
 * including the paged bus fixture without the minimal stack. */
bool g_tailcall_context_valid;
static uint16 last_register;
static uint16 last_register_value;
static unsigned handler_calls;
static uint8 selected_variant;
static unsigned continuation_calls;
static bool preserve_dispatch_transport;
static uint8 dispatch_live_pb, dispatch_live_hrv, handler_pb, handler_hrv;
static uint8 continuation_mx;
static uint8 continuation_host_return_valid;
static unsigned runner_error_count;
static SrRunnerErrorCode runner_error_code;
static uint32_t runner_error_pc;
static SrRunnerEvent dispatch_events[3];
static unsigned dispatch_event_count;

/* This CPU-state unit keeps the transient context provider separate. The
 * infrastructure/generated fixtures exercise its actual one-shot storage. */
static SrNativeContinuationLeaf dispatch_selected_leaf;
static uint32 dispatch_selected_pc;
/* This unit tests actual registry dispatch against a configured selector port.
 * cpu_infra_test separately proves the real transient context lifecycle. */
SrNativeContinuationLeaf sr_take_dispatch_leaf(CpuState *cpu, uint32 pc24) {
    (void)cpu;
    const SrNativeContinuationLeaf leaf = pc24 == dispatch_selected_pc ?
        dispatch_selected_leaf : NULL;
    dispatch_selected_leaf = NULL;
    return leaf;
}

void sr_apply_native_continuation_transport(CpuState *cpu) {
    if (preserve_dispatch_transport) {
        cpu->PB = dispatch_live_pb;
        cpu->host_return_valid = dispatch_live_hrv;
    }
}

void sr_runner_emit_event(Snes *snes, SrEventMask event_mask,
                          SrRunnerEvent *event) {
    (void)snes;
    if (event_mask == SR_EVENT_MASK_DYNAMIC_DISPATCH && event != NULL &&
        dispatch_event_count < 3u) {
        dispatch_events[dispatch_event_count++] = *event;
    }
}

void sr_runner_emit_memory_write(Snes *snes, SrMemoryRegion region,
                                 uint32_t address, uint32_t previous_value,
                                 uint32_t value, uint32_t width_bytes) {
    (void)snes;
    (void)region;
    (void)address;
    (void)previous_value;
    (void)value;
    (void)width_bytes;
}

void sr_runner_emit_error(Snes *snes, SrRunnerErrorCode code,
                          uint32_t flags, uint32_t pc24,
                          uint32_t source_pc24, const char *label) {
    (void)snes;
    (void)flags;
    (void)source_pc24;
    (void)label;
    ++runner_error_count;
    runner_error_code = code;
    runner_error_pc = pc24;
}

int sr_trace_active(void) { return 0; }
void sr_trace_dispmiss(uint32 from_pc, uint32 to_pc) {
    (void)from_pc;
    (void)to_pc;
}

static RecompReturn variant_handler(CpuState *cpu, uint8 variant) {
    ++handler_calls;
    selected_variant = variant;
    handler_pb = cpu->PB;
    handler_hrv = cpu->host_return_valid;
    ++cpu->A;
    return RECOMP_RETURN_SKIP_1;
}

#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_MINIMAL_ACTIVATION_STACK
PairedTailDriver *g_sr_paired_tail_driver;
int g_hle_tail_request_depth;
static RecompReturn threaded_handler(CpuState *cpu);
#endif

static RecompReturn handler_m0x0(CpuState *cpu) {
    return variant_handler(cpu, 0u);
}
static RecompReturn handler_m0x1(CpuState *cpu) {
    return variant_handler(cpu, 1u);
}
static RecompReturn handler_m1x0(CpuState *cpu) {
    return variant_handler(cpu, 2u);
}
static RecompReturn handler_m1x1(CpuState *cpu) {
    return variant_handler(cpu, 3u);
}

static RecompReturn tail_handler(CpuState *cpu) {
    (void)cpu;
    g_tailcall_pc24 = 0x018000u;
    g_tailcall_miss_s = 0x01f0u;
    g_tailcall_src24 = 0x028000u;
    return RECOMP_RETURN_TAILCALL;
}

static RecompReturn continuation_handler(CpuState *cpu) {
    ++continuation_calls;
    continuation_mx = (uint8)(((cpu->m_flag & 1u) << 1) |
                              (cpu->x_flag & 1u));
    continuation_host_return_valid = cpu->host_return_valid;
    return RECOMP_RETURN_SKIP_2;
}

static bool recover_test_dispatch(uint32 source_pc24, uint32 target_pc24) {
    (void)target_pc24;
    return source_pc24 == 0x018900u;
}

static void run_test_frame(void) {}

static const RtlGameExecutionApi test_game_execution = {
    .struct_size = RTL_GAME_EXECUTION_API_V2_SIZE,
    .run_frame = run_test_frame,
    .recover_dispatch_miss = recover_test_dispatch,
};

static unsigned recursion_entries;
static bool alternate_recursion_banks;

static RecompReturn recursion_handler(CpuState *cpu) {
    if (++recursion_entries == 30u) return RECOMP_RETURN_SKIP_2;
    uint32 source = ((uint32)cpu->PB << 16) | 0x8000u;
    uint32 target = alternate_recursion_banks && cpu->PB == 3u ? 0x048000u : 0x038000u;
    return sr_dispatch_once_from(cpu, target, 0x01e0u, source);
}

const DispatchEntry g_dispatch_table[] = {
    {0x018000u, {handler_m0x0, handler_m0x1,
                 handler_m1x0, handler_m1x1}},
    {0x018300u, {continuation_handler, continuation_handler,
                 continuation_handler, continuation_handler}},
    {0x018400u, {continuation_handler, continuation_handler,
                 continuation_handler, continuation_handler}},
    {0x028000u, {tail_handler, NULL, NULL, tail_handler}},
    {0x038000u, {recursion_handler, recursion_handler, recursion_handler, recursion_handler}},
    {0x048000u, {recursion_handler, recursion_handler, recursion_handler, recursion_handler}},
#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_MINIMAL_ACTIVATION_STACK
    {0x058000u, {threaded_handler, NULL, NULL, NULL}},
#endif
};
const unsigned g_dispatch_table_count =
    sizeof(g_dispatch_table) / sizeof(g_dispatch_table[0]);
const RtlGameExecutionApi *g_rtl_game_execution;

static uint16 rdnmi_register_reads[4];
static uint32 rdnmi_guest_pc;
static unsigned rdnmi_register_count;

uint8 snes_readReg_at(Snes *snes, uint16 address, uint32 read_site_pc24) {
    (void)snes;
    if (rdnmi_register_count < 4u)
        rdnmi_register_reads[rdnmi_register_count++] = address;
    rdnmi_guest_pc = read_site_pc24;
    return (uint8)address;
}

uint8 ReadReg(uint16 reg) {
    last_register = reg;
    return 0x5au;
}
uint16 ReadRegWord(uint16 reg) {
    last_register = reg;
    return 0xa55au;
}
void WriteReg(uint16 reg, uint8 value) {
    last_register = reg;
    last_register_value = value;
}
void WriteRegWord(uint16 reg, uint16 value) {
    last_register = reg;
    last_register_value = value;
}
uint8 *RomPtr(uint32 address) {
    return &rom[(((address >> 16) << 15) | (address & 0x7fffu)) &
                (sizeof(rom) - 1u)];
}

static int failures;
static void check(int condition, const char *message) {
    if (!condition) {
        fprintf(stderr, "runtime CPU state failed: %s\n", message);
        ++failures;
    }
}

#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_MINIMAL_ACTIVATION_STACK
static RecompReturn threaded_handler(CpuState *cpu) {
    const uint32 entry = 0x10000u | cpu->S;
    const uint32 target = 0x058010u;
    const uint32 site = 0x058002u;
    PairedTailDriver owner = {NULL, cpu, cpu->S, 1, 0};
    g_recomp_stack_top = 1;
    g_tailcall_pc24 = 0x123456u;
    check(!sr_try_threaded_jump(cpu, entry, target, site), "no paired driver");
    check(!sr_command_frame(cpu, cpu->S), "command loop requires a paired driver");
    g_sr_paired_tail_driver = &owner;
    check(!sr_try_threaded_jump(cpu, cpu->S, target, site), "unowned return");
    check(sr_command_frame(cpu, cpu->S) != NULL &&
          !sr_command_frame(cpu, cpu->S + 1), "command loop requires the active return scope");
    check(!sr_try_threaded_jump(cpu, entry, target | (1u << 24), site) &&
          !sr_try_threaded_jump(cpu, entry, target | (1u << 25), site), "width mismatch");
    cpu->S += 2;
    check(!sr_try_threaded_jump(cpu, entry, target, site), "popped return");
    cpu->S -= 2;
    ++owner.activation_depth;
    check(!sr_try_threaded_jump(cpu, entry, target, site), "different activation");
    check(!sr_command_frame(cpu, cpu->S), "command loop cannot consume a stale owner");
    --owner.activation_depth;
    g_tailcall_context_valid = true;
    check(!sr_try_threaded_jump(cpu, entry, target, site) && g_tailcall_context_valid,
          "pending transfer preserved");
    g_tailcall_context_valid = false;
    g_sr_paired_tail_owner = &owner;
    check(!sr_try_threaded_jump(cpu, entry, target, site), "adoption in progress");
    check(!sr_command_frame(cpu, cpu->S), "no command loop during adoption");
    g_sr_paired_tail_owner = NULL;
    g_sr_runner_event_mask = SR_EVENT_MASK_DYNAMIC_DISPATCH;
    check(!sr_try_threaded_jump(cpu, entry, target, site), "dispatch observer active");
    check(!sr_command_frame(cpu, cpu->S), "dispatch observation requires every command");
    g_sr_runner_event_mask = SR_EVENT_MASK_EXECUTION_BLOCK;
    check(!sr_command_frame(cpu, cpu->S), "block observation requires every command");
    g_sr_runner_event_mask = 0;
    check(g_tailcall_pc24 == 0x123456u && !cpu->host_return_valid, "no mutation on guard miss");
    check(sr_try_threaded_jump(cpu, entry, target, site) &&
          g_recomp_stack_top == 1 && cpu->host_return_valid && cpu->PB == 5 &&
          g_tailcall_pc24 == target && g_tailcall_src24 == site &&
          g_tailcall_miss_s == cpu->S, "reuse same activation and update dispatch state");
    g_sr_paired_tail_driver = NULL;
    g_recomp_stack_top = 0;
    return RECOMP_RETURN_SKIP_1;
}

static void test_indexed_dispatch(void) {
    CpuState cpu = {0};
    cpu.S = 0x1fd;
    cpu.host_return_valid = 1;
    cpu.x_flag = 1;
    const unsigned before = handler_calls;
    SrNativeContinuationLeaf leaf = sr_lookup_indirect_dispatch(&cpu, 0x818000);
    check(leaf == handler_m0x1 &&
          sr_dispatch_indexed_first(&cpu, 0x818000, 0x818400, leaf) == RECOMP_RETURN_SKIP_1 &&
          handler_calls == before + 1 && handler_pb == 0x81 && !handler_hrv,
          "resolved indexed entry retains the actual PB on a mirrored target");
    check(sr_dispatch_indexed_first(&cpu, 0x028000, 0x028400, tail_handler) ==
          RECOMP_RETURN_SKIP_1 && handler_calls == before + 2 && handler_pb == 1,
          "an ordinary outward tail uses the registry after a resolved first call");
    PairedTailDriver parent = {NULL, &cpu, cpu.S, 1, 0};
    g_sr_paired_tail_owner = &parent;
    check(sr_dispatch_indexed_first(&cpu, 0x028000, 0x028400, tail_handler) ==
          RECOMP_RETURN_TAILCALL && handler_calls == before + 2 &&
          g_sr_paired_tail_owner == &parent && g_tailcall_pc24 == 0x018000,
          "an adopted indexed tail stays pending for its owner");
    g_sr_paired_tail_owner = NULL;
}

static void test_threaded_jump(void) {
    CpuState cpu = {0};
    cpu.S = 0x1f0u;
    check(cpu_dispatch_pc(&cpu, 0x058000u, cpu.S) == RECOMP_RETURN_SKIP_1,
          "threaded handler returned through the original driver");
}
#endif

static void test_registers(void) {
    CpuState cpu;
    cpu_state_init(&cpu, g_ram);
    check(cpu.S == 0x01ffu && cpu.P == 0x34u && cpu.m_flag && cpu.x_flag &&
              cpu.emulation && cpu._flag_I,
          "reset state");
    cpu.A = 0xab00u;
    cpu_write_a8(&cpu, 0x34u);
    check(cpu.A == 0xab34u && cpu_read_b(&cpu) == 0xabu,
          "8-bit accumulator preservation");
    cpu.X = 0xabcd;
    cpu_write_x8(&cpu, 0x12u);
    check(cpu.X == 0x12u, "8-bit index zero extension");
    cpu.P = CPU_P_N | CPU_P_X | CPU_P_C;
    cpu.X = 0xff12u;
    cpu_p_to_mirrors(&cpu);
    check(cpu._flag_N && cpu._flag_C && cpu.x_flag && cpu.X == 0x12u,
          "P-to-mirror synchronization");
    cpu_mirrors_to_p(&cpu);
    check(cpu.P == (CPU_P_N | CPU_P_X | CPU_P_C),
          "mirror-to-P synchronization");
}

static void test_memory(void) {
    CpuState cpu;
    cpu_state_init(&cpu, g_ram);
    memset(g_ram, 0, sizeof(g_ram));
    cpu_write16(&cpu, 0x7eu, 0x1234u, 0xbeefu);
    check(cpu_read16(&cpu, 0x00u, 0x1234u) == 0xbeefu,
          "WRAM low-bank mirror");
    cpu_write8(&cpu, 0x7fu, 0x4321u, 0x77u);
    check(g_ram[0x14321u] == 0x77u, "WRAM high bank");
    g_ram[0xffffu]=0x12u;g_ram[0u]=0x34u;g_ram[0x10000u]=0x56u;
    check(cpu_read16_bank_wrap(&cpu,0x7eu,0xffffu)==0x3412u &&
          cpu_read16(&cpu,0x7eu,0xffffu)==0x5612u,
          "indirect pointer wraps its bank while ordinary data carries");
    cpu_write16(&cpu, 0x00u, 0x2140u, 0x2211u);
    check(last_register == 0x2140u && last_register_value == 0x2211u &&
              g_apu_pace_cycles_estimate == 8u,
          "hardware-register routing and APU pacing");
    check(cpu_read8(&cpu, 0x80u, 0x2100u) == 0x5au &&
              last_register == 0x2100u,
          "mirrored hardware read");
    check(cpu_read8_at(&cpu, 0x80u, 0x4210u, 0x019293u) == 0x10u &&
              rdnmi_register_count == 1u && rdnmi_register_reads[0] == 0x4210u &&
              rdnmi_guest_pc == 0x019293u, "mirrored RDNMI keeps the guest read PC");
    check(cpu_read16_at(&cpu, 0x00u, 0x420fu, 0x019290u) == 0x100fu &&
              rdnmi_register_count == 3u && rdnmi_register_reads[1] == 0x420fu &&
              rdnmi_register_reads[2] == 0x4210u &&
              rdnmi_guest_pc == 0x019290u, "word read reaches RDNMI in byte order");
    g_ram[0x4210] = 0xb6u;
    check(cpu_read8_at(&cpu, 0x7eu, 0x4210u, 0x019293u) == 0xb6u &&
              rdnmi_register_count == 3u, "read-site metadata preserves WRAM routing");
    cpu_write8(&cpu, 0x70u, 0x0010u, 0x66u);
    check(cpu_read8(&cpu, 0xf0u, 0x0010u) == 0x66u,
          "LoROM SRAM mirrors");
    *RomPtr(0x018123u) = 0x9cu;
    check(cpu_read8(&cpu, 0x01u, 0x8123u) == 0x9cu, "ROM read");
}

static void test_stack_and_dispatch(void) {
    CpuState cpu;
    cpu_state_init(&cpu, g_ram);
    cpu.emulation = 0u;
    cpu.PB = 3u;
    cpu._flag_C = 1u;
    cpu_push_interrupt_frame(&cpu);
    check(cpu.S == 0x01fbu && g_ram[0x01ffu] == 3u &&
              g_ram[0x01fcu] == (CPU_P_M | CPU_P_X | CPU_P_I | CPU_P_C),
          "native interrupt frame");
    cpu_state_init(&cpu, g_ram);
    cpu.m_flag = 0u;
    cpu.x_flag = 0u;
    cpu.A = 10u;
    handler_calls = 0u;
    selected_variant = 0xffu;
    runner_error_count = 0u;
    g_sr_runner_event_mask = SR_EVENT_MASK_ERROR;
    check(cpu_dispatch_pc(&cpu, 0x818000u, 0x01f0u) ==
              RECOMP_RETURN_SKIP_1 &&
              cpu.A == 11u && handler_calls == 1u && selected_variant == 0u,
          "LoROM mirror dispatch variant");
    cpu.S = 0x0100u;
    check(cpu_dispatch_pc(&cpu, 0x777777u, 0x0123u) ==
              RECOMP_RETURN_NORMAL && cpu.S == 0x0123u &&
              runner_error_count == 1u &&
              runner_error_code == SR_RUNNER_ERROR_DISPATCH_MISS &&
              runner_error_pc == 0x777777u,
          "dispatch miss stack restore");
    cpu.S = 0x0100u;
    *RomPtr(0x018500u) = 0x60u;
    g_ram[0x0101u] = 0xffu;
    g_ram[0x0102u] = 0x7fu;
    check(cpu_dispatch_pc(&cpu, 0x018500u, 0x0130u) ==
              RECOMP_RETURN_SKIP_1 && handler_calls == 2u &&
              cpu.S == 0x0102u,
          "bare RTS dispatch following");
    cpu.S = 0x0100u;
    *RomPtr(0x018510u) = 0x6bu;
    g_ram[0x0101u] = 0xffu;
    g_ram[0x0102u] = 0x7fu;
    g_ram[0x0103u] = 0x01u;
    check(cpu_dispatch_pc(&cpu, 0x018510u, 0x0130u) ==
              RECOMP_RETURN_SKIP_1 && handler_calls == 3u &&
              cpu.S == 0x0103u,
          "bare RTL dispatch following");
    cpu.S = 0x0100u;
    *RomPtr(0x018520u) = 0x60u;
    g_ram[0x0101u] = 0xffu;
    g_ram[0x0102u] = 0x86u;
    check(cpu_dispatch_pc(&cpu, 0x018520u, 0x0130u) ==
              RECOMP_RETURN_NORMAL && cpu.S == 0x0130u,
          "bare-return chain miss restores caller stack");
    cpu.S = 0x01f0u;
    cpu.host_return_valid = 1;
    check(sr_dispatch_once_from(&cpu, 0x028000u, 0x01f0u, 0x018900u) ==
              RECOMP_RETURN_TAILCALL && handler_calls == 3u && cpu.PB == 2u &&
              cpu.host_return_valid == 0 && g_tailcall_pc24 == 0x018000u,
          "single-body registry dispatch returns outward token before invoking its target");
    check(cpu_dispatch_pc(&cpu, 0x028000u, 0x01f0u) ==
              RECOMP_RETURN_SKIP_1 && handler_calls == 4u,
          "flat tail dispatch");
    PairedTailDriver *owner = (PairedTailDriver *)(void *)&cpu;
    g_sr_paired_tail_owner = owner; /* opaque token; dispatch must not dereference it */
    check(cpu_dispatch_pc(&cpu, 0x028000u, 0x01f0u) ==
              RECOMP_RETURN_TAILCALL && handler_calls == 4u &&
              g_sr_paired_tail_owner == owner && g_tailcall_pc24 == 0x018000u,
          "an adopted outer tail propagates without dispatching its continuation early");
    g_sr_paired_tail_owner = NULL; /* the owner consumes the token */
    check(cpu_dispatch_pc_from(&cpu, g_tailcall_pc24, g_tailcall_miss_s,
                               g_tailcall_src24) == RECOMP_RETURN_SKIP_1 &&
              handler_calls == 5u,
          "the adopted continuation dispatches exactly once after its owner resumes");
    g_sr_runner_event_mask = 0u;
    cpu.m_flag = cpu.x_flag = 0;
    check(sr_dispatch_vector_row(&cpu, 0x028000u, cpu.S, 0x808100u, 3) ==
              RECOMP_RETURN_SKIP_1 && handler_calls == 6u,
          "a vector row follows an unowned tail exactly once");
    g_sr_paired_tail_owner = owner;
    check(sr_dispatch_vector_row(&cpu, 0x028000u, cpu.S, 0x808100u, 3) ==
              RECOMP_RETURN_TAILCALL && handler_calls == 6u,
          "a vector row preserves an outer adopted continuation");
    g_sr_paired_tail_owner = NULL;
    g_tailcall_context_valid = true;
    dispatch_selected_pc = 0x018000u;
    dispatch_selected_leaf = handler_m1x1;
    check(sr_dispatch_vector_row(&cpu, 0x018000u, cpu.S, 0x808100u, 0) ==
              RECOMP_RETURN_SKIP_1 && selected_variant == 3 &&
              dispatch_selected_leaf == NULL,
          "pending transport precedes the static vector row");
    g_tailcall_context_valid = false;
    check(sr_dispatch_vector_row(&cpu, 0x018000u, cpu.S, 0x808100u, 0) ==
              RECOMP_RETURN_SKIP_1 && selected_variant == 0,
          "vector entry uses live M/X after consuming the override");
    cpu.x_flag = 1;
    check(sr_dispatch_vector_row(&cpu, 0x018000u, cpu.S, 0x808100u, 3) ==
              RECOMP_RETURN_SKIP_1 && selected_variant == 1,
          "a changed registry row falls back to the requested vector");
    g_sr_runner_event_mask = SR_EVENT_MASK_ERROR;
    runner_error_count = 0;
    check(sr_dispatch_vector_row(&cpu, 0x028000u, 0x01c0u, 0x808100u, 3) ==
              RECOMP_RETURN_NORMAL && cpu.S == 0x01c0u &&
              runner_error_count == 1u && runner_error_pc == 0x028000u,
          "a missing vector width retains dispatch miss recovery and reporting");
    g_sr_runner_event_mask = 0u;
}

static void test_hirom_memory_routing(void) {
    CpuState cpu;
    Cart cart = {0};
    Snes snes = {0};
    cart.type = SR_CART_MAPPING_HIROM;
    snes.cart = &cart;
    g_snes = &snes;
    cpu_state_init(&cpu, g_ram);
    memset(save_ram, 0, sizeof(save_ram));
    *RomPtr(0xf00000u) = 0x6du;
    check(cpu_read8(&cpu, 0xf0u, 0) == 0x6du,
          "HiROM full-bank ROM read must not hit LoROM SRAM shortcut");
    cpu_write8(&cpu, 0xf0u, 0, 0xa5u);
    check(save_ram[0] == 0u && *RomPtr(0xf00000u) == 0x6du,
          "write to HiROM ROM must not modify SRAM or ROM");
    cpu_write8(&cpu, 0x30u, 0x6010u, 0x7bu);
    check(cpu_read8(&cpu, 0xb0u, 0x6010u) == 0x7bu,
          "HiROM SRAM CPU helpers agree across bank mirrors");

    /* A DSP-1 board: the chip owns $00-$1F:6000-7FFF, so the CPU helpers must
     * hand those to the cart instead of their own save-RAM decoding. No chip is
     * attached here, so its window reads zero. */
    cart.chip = SR_CART_CHIP_DSP1;
    memset(save_ram, 0, sizeof(save_ram));
    cpu_write16(&cpu, 0x00u, 0x6000u, 0x1234u);
    cpu_write8(&cpu, 0x9fu, 0x7fffu, 0x56u);
    {
        unsigned index, touched = 0u;
        for (index = 0u; index < sizeof(save_ram); ++index) touched |= save_ram[index];
        check(touched == 0u, "chip-window writes must not land in save RAM");
    }
    check(cpu_read16(&cpu, 0x00u, 0x7000u) == 0u && cpu_read8(&cpu, 0x80u, 0x6000u) == 0u,
          "chip-window reads come from the cart device");
    cpu_write8(&cpu, 0x30u, 0x6010u, 0x7bu);
    check(cpu_read8(&cpu, 0xb0u, 0x6010u) == 0x7bu,
          "save RAM keeps $20-$3F on a DSP-1 board");

    /* With an image loaded, the upper half of a bank reads it at the board's own
     * offset, in every mirror, and the WRAM banks stay WRAM. */
    cart.romSize = 0x80000u;
    rom[0x058123u] = 0xabu;
    rom[0x058124u] = 0xcdu;
    rom[0x05ffffu] = 0x11u;
    check(cpu_read8(&cpu, 0x05u, 0x8123u) == 0xabu && cpu_read8(&cpu, 0x85u, 0x8123u) == 0xabu &&
          cpu_read8(&cpu, 0xc5u, 0x8123u) == 0xabu && cpu_read8(&cpu, 0xcdu, 0x8123u) == 0xabu,
          "HiROM upper-half reads index the image by bank and address, wrapped to its size");
    check(cpu_read16(&cpu, 0x85u, 0x8123u) == 0xcdabu, "a word read takes both bytes from the image");
    check(cpu_read8(&cpu, 0x05u, 0xffffu) == 0x11u, "the last byte of a bank is still that bank's");
    g_ram[0x8123u] = 0x5au;
    g_ram[0x18123u] = 0xa5u;
    check(cpu_read8(&cpu, 0x7eu, 0x8123u) == 0x5au && cpu_read8(&cpu, 0x7fu, 0x8123u) == 0xa5u,
          "the WRAM banks are not ROM above $8000");
    cart.type = SR_CART_MAPPING_LOROM;
    rom[0x010123u] = 0x77u;
    check(cpu_read8(&cpu, 0x02u, 0x8123u) == 0x77u && cpu_read8(&cpu, 0x82u, 0x8123u) == 0x77u,
          "LoROM upper-half reads use 32 KiB banks");
    /* The same chip declaration replaces upper ROM mirrors on small LoROM.
     * No firmware is attached, so a device read must return zero. */
    rom[0] = 0xa5;
    rom[1] = 0x5a;
    check(cpu_read8(&cpu, 0x20, 0x8000) == 0 &&
          cpu_read16(&cpu, 0xa0, 0x8000) == 0 &&
          cpu_read16(&cpu, 0x80, 0x8000) == 0x5aa5,
          "ordinary and fast low-bank LoROM reads respect chip selection");
    cart.chip = SR_CART_CHIP_NONE;
    check(cpu_read16(&cpu, 0xa0, 0x8000) == 0x5aa5, "plain LoROM mirror restored");
    cart.romSize = 0u;
    g_snes = NULL;
}

static void test_dispatch_recursion_limit(void) {
    CpuState cpu;
    const SrEventMask saved_events = g_sr_runner_event_mask;
    g_sr_runner_event_mask = SR_EVENT_MASK_ERROR;
    for (unsigned i = 0; i < 2; ++i) {
        cpu_state_init(&cpu, g_ram);
        recursion_entries = runner_error_count = 0;
        alternate_recursion_banks = false;
        check(sr_dispatch_once_from(&cpu, 0x038000u, 0x01e0u, 0x018000u) == RECOMP_RETURN_NORMAL &&
                  recursion_entries == 24u && runner_error_count == 1u &&
                  runner_error_code == SR_RUNNER_ERROR_DISPATCH_RECURSION_LIMIT &&
                  runner_error_pc == 0x038000u && cpu.S == 0x01e0u,
              "dispatch counts repeats of the exact PC and restores S at the limit");
        cpu.S = 0x01ffu;
        recursion_entries = runner_error_count = 0;
        alternate_recursion_banks = true;
        check(sr_dispatch_once_from(&cpu, 0x038000u, 0x01e0u, 0x018000u) == RECOMP_RETURN_SKIP_2 &&
                  recursion_entries == 30u && runner_error_count == 0u && cpu.S == 0x01ffu,
              "distinct PCs can nest past 24 total frames after an earlier chain unwinds");
    }
    g_sr_runner_event_mask = saved_events;
}

static void test_dispatch_mx_variants(void) {
    CpuState cpu;
    unsigned variant;
    for (variant = 0u; variant < 4u; ++variant) {
        cpu_state_init(&cpu, g_ram);
        cpu.emulation = 0u;
        cpu.m_flag = (uint8)(variant >> 1);
        cpu.x_flag = (uint8)(variant & 1u);
        selected_variant = 0xffu;
        check(cpu_dispatch_pc(&cpu, 0x018000u, 0x01ffu) ==
                  RECOMP_RETURN_SKIP_1 && selected_variant == variant,
              "dispatch selects exact runtime M/X variant");
    }
}

static void test_dispatch_native_transport(void) {
    enum { kRegistryBank = 1, kMirrorBank = 0x80,
           kRegistryEntry = 0x018000, kSourceEntry = 0x018100 };
    CpuState cpu;
    const uint8 banks[] = {0, kRegistryBank, kMirrorBank};
    for (unsigned bank = 0; bank < sizeof(banks) / sizeof(*banks); ++bank) {
        for (uint8 hint = 0; hint < 2; ++hint) {
            cpu_state_init(&cpu, g_ram);
            cpu.PB = dispatch_live_pb = banks[bank];
            cpu.host_return_valid = dispatch_live_hrv = hint;
            preserve_dispatch_transport = true;
            check(cpu_dispatch_pc_from(&cpu, kRegistryEntry, cpu.S, kSourceEntry) ==
                  RECOMP_RETURN_SKIP_1 && handler_pb == banks[bank] && handler_hrv == hint,
                  "authored body selection retains live PB/hint at entry");
            preserve_dispatch_transport = false;
            check(cpu_dispatch_pc_from(&cpu, kRegistryEntry, cpu.S, kSourceEntry) ==
                  RECOMP_RETURN_SKIP_1 && handler_pb == kRegistryBank && handler_hrv == 0,
                  "legacy registry dispatch installs target PB and clears the hint");
        }
    }
}

static void test_dispatch_selected_native_leaf(void) {
    enum { kSelectedPc = 0x018000, kMirroredPc = 0x818000,
           kUnregisteredPc = 0x0199ca, kSource = 0x018100, kLiveBank = 0x80,
           kSelectedWidths = 4, kSelectedLiteralStatus = CPU_P_D | CPU_P_I,
           kSelectedTailPc = 0x028000 };
    CpuState cpu;
    for (uint8 width = 0; width < kSelectedWidths; ++width) {
        cpu_state_init(&cpu, g_ram);
        cpu.emulation = 0;
        cpu.m_flag = width >> 1;
        cpu.x_flag = width & 1u;
        /* Literal P remains independent from dispatch width mirrors. */
        cpu.P = kSelectedLiteralStatus;
        cpu.PB = dispatch_live_pb = kLiveBank;
        cpu.host_return_valid = dispatch_live_hrv = 1;
        preserve_dispatch_transport = true;
        const CpuState before = cpu;
        dispatch_selected_pc = kSelectedPc;
        dispatch_selected_leaf = handler_m1x1;
        check(sr_dispatch_once_from(&cpu, kSelectedPc, cpu.S, kSource) ==
              RECOMP_RETURN_SKIP_1 && selected_variant == 3 &&
              handler_pb == kLiveBank && handler_hrv == 1 &&
              cpu.m_flag == before.m_flag && cpu.x_flag == before.x_flag &&
              cpu.P == before.P && cpu.S == before.S,
              "borrowed exact leaf wins without projecting live flags or transport");
        check(sr_dispatch_once_from(&cpu, kSelectedPc, cpu.S, kSource) ==
              RECOMP_RETURN_SKIP_1 && selected_variant == width,
              "second dispatch reverts to normal live-width registry lookup");
        dispatch_selected_leaf = handler_m1x1;
        check(sr_dispatch_once_from(&cpu, kMirroredPc, cpu.S, kSource) ==
              RECOMP_RETURN_SKIP_1 && selected_variant == width &&
              dispatch_selected_leaf == NULL,
              "mirrored PC uses registry and discards unrelated first override");
        dispatch_selected_pc = kUnregisteredPc;
        dispatch_selected_leaf = handler_m1x1;
        check(sr_dispatch_once_from(&cpu, kUnregisteredPc, cpu.S, kSource) ==
              RECOMP_RETURN_SKIP_1 && selected_variant == 3,
              "borrowed exact body does not need a synthetic registry root");
        preserve_dispatch_transport = false;
    }
    cpu_state_init(&cpu, g_ram);
    cpu.emulation = 0;
    cpu.m_flag = 0;
    cpu.x_flag = 0;
    dispatch_selected_pc = kSelectedTailPc;
    dispatch_selected_leaf = tail_handler;
    const unsigned calls = handler_calls;
    check(cpu_dispatch_pc_from(&cpu, dispatch_selected_pc, cpu.S, kSource) ==
          RECOMP_RETURN_SKIP_1 && handler_calls == calls + 1 && selected_variant == 0,
          "outward transfer leaves the selected leaf and uses ordinary registry lookup");
}

static void test_resolved_dispatch_trace_matches_registry(void) {
    CpuState cpu;
    cpu_state_init(&cpu, g_ram);
    cpu.emulation = 0u;
    cpu.m_flag = 1u;
    cpu.x_flag = 0u;
    cpu.X = 0x1234u;
    cpu.S = 0x01e0u;
    snes_frame_counter = 47;
    dispatch_event_count = 0u;
    memset(dispatch_events, 0, sizeof(dispatch_events));
    g_sr_runner_event_mask = SR_EVENT_MASK_DYNAMIC_DISPATCH;

    cpu_trace_resolved_dispatch(&cpu, 0x018000u, 0x018900u);
    check(cpu_dispatch_pc_from(&cpu, 0x018000u, 0x01f0u, 0x018900u) ==
              RECOMP_RETURN_SKIP_1,
          "registry dispatch used for semantic trace comparison");
    check(dispatch_event_count == 2u,
          "direct and registry dispatch each emit one semantic event");
    if (dispatch_event_count == 2u) {
        const SrRunnerEvent *direct = &dispatch_events[0];
        const SrRunnerEvent *registry = &dispatch_events[1];
        check(direct->type == registry->type &&
                  direct->frame_counter == registry->frame_counter &&
                  direct->flags == registry->flags &&
                  direct->cpu_flags == registry->cpu_flags &&
                  direct->pc24 == registry->pc24 &&
                  direct->source_pc24 == registry->source_pc24 &&
                  direct->register_x == registry->register_x &&
                  direct->stack_pointer == registry->stack_pointer,
              "direct and registry dispatch event payloads match");
        check(direct->label == NULL && registry->label == g_last_recomp_func,
              "semantic edge omits lowering-dependent function label");
    }
    g_sr_runner_event_mask = 0u;
}

static void test_trapped_dispatch_trace_queries_registry_without_execution(void) {
    CpuState cpu;
    cpu_state_init(&cpu, g_ram);
    cpu.emulation = 0u;
    cpu.m_flag = 0u;
    cpu.x_flag = 1u;
    cpu.X = 0x4567u;
    cpu.S = 0x01d0u;
    snes_frame_counter = 91;
    dispatch_event_count = 0u;
    handler_calls = 0u;
    memset(dispatch_events, 0, sizeof(dispatch_events));
    g_sr_runner_event_mask = SR_EVENT_MASK_DYNAMIC_DISPATCH;

    cpu_trace_trapped_dispatch(&cpu, 0x018000u, 0x05db84u);
    cpu_trace_trapped_dispatch(&cpu, 0x018111u, 0x05db84u);
    cpu_trace_trapped_dispatch(&cpu, 0x818000u, 0x05db84u);

    check(dispatch_event_count == 3u && handler_calls == 0u,
          "trapped dispatch records registry evidence without executing");
    if (dispatch_event_count == 3u) {
        check(dispatch_events[0].flags ==
                  (SR_EVENT_DISPATCH_FOUND | SR_EVENT_DISPATCH_TRAPPED),
              "trapped generated target is marked found");
        check(dispatch_events[1].flags == SR_EVENT_DISPATCH_TRAPPED,
              "trapped missing target remains observable");
        check(dispatch_events[2].flags ==
                  (SR_EVENT_DISPATCH_FOUND | SR_EVENT_DISPATCH_MIRRORED |
                   SR_EVENT_DISPATCH_TRAPPED),
              "trapped mirrored target reports registry resolution");
        check(dispatch_events[1].pc24 == 0x018111u &&
                  dispatch_events[1].source_pc24 == 0x05db84u &&
                  dispatch_events[1].register_x == 0x4567u &&
                  dispatch_events[1].stack_pointer == 0x01d0u &&
                  dispatch_events[1].frame_counter == 91u,
              "trapped dispatch preserves target, site, and live state");
    }
    g_sr_runner_event_mask = 0u;
}

static void test_missing_pushed_return_is_handler_evidence(void) {
    CpuState cpu;
    cpu_state_init(&cpu, g_ram);
    cpu.emulation = 0u;
    cpu.m_flag = 0u;
    cpu.x_flag = 1u;
    cpu.S = 0x01d0u;
    dispatch_event_count = 0u;
    handler_calls = 0u;
    memset(dispatch_events, 0, sizeof(dispatch_events));
    rom[0x8900u] = 0x6bu; /* $01:8900 RTL: opcode alone is ambiguous. */
    g_sr_runner_event_mask = SR_EVENT_MASK_DYNAMIC_DISPATCH;
    cpu_trace_missing_pushed_target(&cpu, 0x018000u, 0x018900u);
    cpu_trace_missing_pushed_target(&cpu, 0x818000u, 0x018900u);
    check(dispatch_event_count == 0u && handler_calls == 0u,
          "known pushed handlers do not add diagnostic/semantic edges");
    cpu_trace_missing_pushed_target(&cpu, 0x018111u, 0x018900u);
    check(dispatch_event_count == 1u &&
              dispatch_events[0].flags == SR_EVENT_DISPATCH_TRAPPED &&
              dispatch_events[0].pc24 == 0x018111u &&
              dispatch_events[0].source_pc24 == 0x018900u &&
              cpu.S == 0x01d0u && handler_calls == 0u,
          "proven pushed RTL miss is not hidden as a caller continuation");
    g_sr_runner_event_mask = 0u;
    cpu_trace_missing_pushed_target(&cpu, 0x018111u, 0x018900u);
    check(dispatch_event_count == 1u, "pushed miss tracing respects event mask");
    rom[0x8900u] = 0u;
}

static void test_missing_dispatch_diagnostic_excludes_continuations(void) {
    CpuState cpu;
    cpu_state_init(&cpu, g_ram);
    cpu.emulation = 0u;
    cpu.m_flag = 1u;
    cpu.x_flag = 0u;
    cpu.S = 0x01e0u;
    cpu_dispatch_diagnostic_reset();

    *RomPtr(0x018600u) = 0xeau;
    *RomPtr(0x018900u) = 0xeau;
    check(cpu_dispatch_pc_from(&cpu, 0x018600u, 0x01f0u, 0x018900u) ==
              RECOMP_RETURN_NORMAL,
          "missing computed handler remains a soft failure");
    check(cpu_dispatch_missing_warning_hits(0x018900u, 0x018600u) == 1u,
          "first missing computed-handler hit is diagnosed");

    for (unsigned hit = 1u; hit < 16u; ++hit) {
        cpu.S = 0x01e0u;
        (void)cpu_dispatch_pc_from(&cpu, 0x018600u, 0x01f0u, 0x018900u);
    }
    check(cpu_dispatch_missing_warning_hits(0x018900u, 0x018600u) == 16u,
          "missing computed-handler hits advance to the loud milestone");

    cpu_dispatch_diagnostic_reset();
    *RomPtr(0x018900u) = 0x60u;
    check(cpu_dispatch_pc_from(&cpu, 0x018600u, 0x01f0u, 0x018900u) ==
              RECOMP_RETURN_NORMAL,
          "missing continuation remains a soft failure");
    check(cpu_dispatch_missing_warning_count() == 0u,
          "RTS/RTL source dispatches are excluded from missing-body warnings");
}

static void test_recovered_branch_handlers(void) {
    CpuState cpu;
    cpu_state_init(&cpu, g_ram);
    cpu.emulation = 0u;
    cpu.m_flag = 0u;
    cpu.x_flag = 1u;
    cpu.S = 0x01e0u;
    g_rtl_game_execution = &test_game_execution;

    *RomPtr(0x0183f0u) = 0x80u; /* BRA $8400 */
    *RomPtr(0x0183f1u) = 0x0eu;
    continuation_calls = 0u;
    check(cpu_dispatch_pc_from(&cpu, 0x0183f0u, 0x01f0u, 0x018900u) ==
              RECOMP_RETURN_SKIP_2 && continuation_calls == 1u &&
              continuation_mx == 1u && cpu.S == 0x01e0u,
          "approved BRA handler resolves without consuming an RTS frame");

    *RomPtr(0x018100u) = 0x82u; /* BRL $8400 */
    *RomPtr(0x018101u) = 0xfdu;
    *RomPtr(0x018102u) = 0x02u;
    continuation_calls = 0u;
    check(cpu_dispatch_pc_from(&cpu, 0x018100u, 0x01f0u, 0x018900u) ==
              RECOMP_RETURN_SKIP_2 && continuation_calls == 1u &&
              continuation_mx == 1u && cpu.S == 0x01e0u,
          "approved BRL handler resolves without consuming an RTS frame");
    g_rtl_game_execution = NULL;
}

static void test_recovered_handler_continuation(void) {
    CpuState cpu;
    cpu_state_init(&cpu, g_ram);
    cpu.emulation = 0u;
    cpu.m_flag = 1u;
    cpu.x_flag = 0u;
    cpu.PB = 1u;
    cpu.S = 0x01e0u;

    /* A policy-approved computed handler may be data rather than emitted code.
     * Treating that miss as an ordinary host unwind skips the handler's RTS
     * continuation, including any REP/SEP epilogue located there. */
    *RomPtr(0x018200u) = 0xeau; /* unresolved handler body (not BRA/BRL/RTS) */
    g_ram[0x01e1u] = 0xffu;    /* RTS return address $82ff -> $8300 */
    g_ram[0x01e2u] = 0x82u;
    continuation_calls = 0u;
    continuation_mx = 0xffu;
    continuation_host_return_valid = 0xffu;
    g_rtl_game_execution = &test_game_execution;

    check(cpu_dispatch_pc_from(&cpu, 0x018200u, 0x01f0u, 0x018900u) ==
              RECOMP_RETURN_SKIP_2,
          "approved unresolved handler resumes its RTS continuation");
    check(continuation_calls == 1u && continuation_mx == 2u,
          "recovered continuation preserves runtime M/X variant");
    check(cpu.S == 0x01e2u && continuation_host_return_valid == 0u,
          "recovered continuation consumes handler frame and is unpaired");
    g_rtl_game_execution = NULL;
}

static unsigned leaf_calls;
static RecompReturn balanced_leaf(CpuState *cpu) {
    ++leaf_calls;
    check(cpu->host_return_valid && g_cpu_return_scope &&
          g_cpu_return_scope->cpu==cpu && g_cpu_return_scope->entry_stack==cpu->S &&
          g_cpu_return_scope->continuation==0x008000 &&
          cpu_read16(cpu,0,cpu->S+1)==0x7fff,"leaf owns paired RTS frame");
    cpu->S+=2;cpu->A=0x1234;return RECOMP_RETURN_NORMAL;
}
static RecompReturn escaping_leaf(CpuState *cpu) {
    cpu->A=0xabcd;return RECOMP_RETURN_SKIP_1;
}
static void test_hle_leaf_call(void) {
    CpuState cpu;cpu_state_init(&cpu,g_ram);cpu.emulation=0;cpu.PB=0;cpu.S=0x1e0;
    CpuReturnScope outer;cpu_return_scope_begin(&outer,&cpu,0x008888,0x1e2,2);
    for(unsigned paired=0;paired<2;++paired) {
        cpu.host_return_valid=(uint8)paired;
        for(unsigned i=0;i<10000;++i)
            check(cpu_invoke_rts_leaf(&cpu,balanced_leaf,0x008000) &&
                  cpu.S==0x1e0 && cpu.A==0x1234 && cpu.host_return_valid==paired &&
                  g_cpu_return_scope==&outer,"bounded calls retain outer stack/owner");
    }
    check(leaf_calls==20000,"leaf invoked once per call");
    check(!cpu_invoke_rts_leaf(NULL,balanced_leaf,0x008000) &&
          !cpu_invoke_rts_leaf(&cpu,NULL,0x008000) &&
          !cpu_invoke_rts_leaf(&cpu,balanced_leaf,0x018000) &&
          !cpu_invoke_rts_leaf(&cpu,balanced_leaf,0x1008000),"reject invalid leaf arguments");
    cpu.emulation=1;check(!cpu_invoke_rts_leaf(&cpu,balanced_leaf,0x008000),"reject emulation leaf stack");cpu.emulation=0;
    cpu.S=1;check(!cpu_invoke_rts_leaf(&cpu,balanced_leaf,0x008000),"reject wrapping leaf stack");
    cpu.S=0x2000;check(!cpu_invoke_rts_leaf(&cpu,balanced_leaf,0x008000),"reject non-WRAM leaf stack");
    cpu.S=0x1e0;
    check(!cpu_invoke_rts_leaf(&cpu,escaping_leaf,0x008000) && cpu.S==0x1de &&
          cpu.A==0xabcd && g_cpu_return_scope==&outer,"failed contract is not repaired into success");
    cpu_return_scope_end(&outer);
}

int main(void) {
#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_MINIMAL_ACTIVATION_STACK
    test_threaded_jump();
#endif
    test_hle_leaf_call();
    test_registers();
    test_memory();
    test_hirom_memory_routing();
    test_stack_and_dispatch();
    test_dispatch_recursion_limit();
    test_dispatch_mx_variants();
    test_dispatch_native_transport();
    test_dispatch_selected_native_leaf();
    test_resolved_dispatch_trace_matches_registry();
    test_trapped_dispatch_trace_queries_registry_without_execution();
    test_missing_pushed_return_is_handler_evidence();
    test_missing_dispatch_diagnostic_excludes_continuations();
    test_recovered_branch_handlers();
    test_recovered_handler_continuation();
#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_MINIMAL_ACTIVATION_STACK
    test_indexed_dispatch();
#endif
    return failures == 0 ? 0 : 1;
}
