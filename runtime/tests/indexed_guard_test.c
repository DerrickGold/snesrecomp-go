#include "snesrecomp/game/apu_sync.h"
#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/promoted.h"
#include "snesrecomp/game/runtime.h"
#include "snesrecomp/game/script.h"
#include "snesrecomp/game/trace.h"
#include "paired_tail_internal.h"
#include "runner_internal.h"
#include <stdio.h>
#include <string.h>

void RtlApuLock(void) {}
void RtlApuUnlock(void) {}

static uint8 ram[0x20000];
static int failures, tried, visited, recursive_depth;
static CpuReturnScope outer;

static void check(int ok, const char *msg) {
    if (!ok) {
        fprintf(stderr, "indexed guard: %s\n", msg);
        ++failures;
    }
}

static void body(CpuState *cpu) {
    cpu->A = cpu->ram[0x1ff];
    cpu->_flag_N = 1;
    ++cpu->ram[0x40];
    cpu_trace_block(cpu, 0x8120);
}

static int try_return(CpuState *cpu, uint32 target) {
    ++tried;
    check(g_cpu_return_scope == &outer && g_recomp_stack_top == 1 &&
          !g_sr_paired_tail_driver && !g_tailcall_context_valid,
          "fast path has no child activation, scope or driver");
    check(cpu->S == 0x1fd && cpu->host_return_valid && cpu->ram[0x1fe] == 2 &&
          cpu->ram[0x1ff] == 0x81, "return bytes precede guarded entry");
    if (target != 0x8102 || cpu->m_flag || cpu->x_flag || cpu->_flag_D) return 0;
    body(cpu);
    return 1;
}

static RecompReturn child(CpuState *cpu) {
    ++visited;
    uint32 entry = sr_function_enter_unnamed(cpu, 0);
    check(entry == 0x101fdu && g_recomp_stack_top == 2 && g_sr_paired_tail_driver &&
          g_cpu_return_scope && g_cpu_return_scope->previous == &outer &&
          g_cpu_return_scope->continuation == 0x8103, "ordinary child has a real scope");
    body(cpu);
    return sr_return_plain(cpu, entry, 0x8120, NULL);
}

static RecompReturn recursive(CpuState *cpu) {
    ++recursive_depth;
    if (recursive_depth == 23)
        check(sr_script_available(cpu, 1) && !sr_script_available(cpu, 2),
              "script depth reserves all nested dispatches");
    if (recursive_depth == 24) {
        check(!sr_script_available(cpu, 1), "script rejects the recursion threshold");
        check(sr_call_indexed_guarded(cpu, 0x210, 0x8100, 0xfffe, try_return) == -1,
              "deep call returns normally");
        return RECOMP_RETURN_NORMAL;
    }
    return cpu_dispatch_pc(cpu, 0x8200, cpu->S);
}

#include "script_calls.inc"

const DispatchEntry g_dispatch_table[] = {
    {0x8102, {child, child, child, child}},
    {0x8112, {child, NULL, NULL, NULL}},
    {0x8130, {script_wrapper, NULL, NULL, NULL}},
    {0x8200, {recursive, NULL, NULL, NULL}},
    {0x8300, {nested_outer, NULL, NULL, NULL}},
    {0x8400, {nested_child, NULL, NULL, NULL}},
    {0x8410, {nested_wrapper, NULL, NULL, NULL}},
    {0x8500, {nested_suffix, nested_suffix, nested_suffix, nested_suffix}},
    {0x808166, {child, NULL, NULL, NULL}},
};
const unsigned g_dispatch_table_count = sizeof g_dispatch_table / sizeof *g_dispatch_table;

enum Scenario {
    STACK_TABLE, ROM_TABLE, DECIMAL, WRONG_WIDTH, OTHER_TARGET,
    EMULATION, PENDING_CONTEXT, PENDING_UNWIND, DEEP, NO_HELPER
};

static void run(enum Scenario test, SrEventMask mask) {
    CpuState cpu = {0};
    cpu.ram = ram;
    cpu.S = 0x1ff;
    cpu.X = 0x200;
    memset(ram, 0, sizeof ram);
    visited = tried = recursive_depth = 0;
    g_sr_runner_event_mask = mask;
    g_sr_current_guest_block = 0;
    RecompStackPush(NULL);
    cpu_return_scope_begin(&outer, &cpu, 0x8123, 0x210, 2);

    /* Base + X wraps to the two bytes pushed by the JSR itself. */
    uint16 base = 0xfffe;
    if (test == ROM_TABLE) base = 0x8100;
    if (test == DECIMAL) cpu._flag_D = 1;
    if (test == WRONG_WIDTH) cpu.x_flag = 1;
    if (test == EMULATION) cpu.emulation = 1;
    if (test == OTHER_TARGET) {
        base = 0x10;
        ram[0x210] = 0x12;
        ram[0x211] = 0x81;
    }
    if (test == PENDING_CONTEXT) cpu_tailcall_inherit_return_context(0x123, 0);
    if (test == PENDING_UNWIND) g_cpu_owned_unwind_scope = &outer;
    if (test == DEEP) {
        check(cpu_dispatch_pc(&cpu, 0x8200, cpu.S) == RECOMP_RETURN_NORMAL &&
              recursive_depth == 24, "dispatch recursion threshold reached");
    } else {
        check(sr_call_indexed_guarded(&cpu, 0x210, 0x8100, base,
                                      test == NO_HELPER ? NULL : try_return) == -1,
              "balanced call resumes");
    }
    check(tried == (!mask && test <= OTHER_TARGET), "eligibility and observers");
    check(visited == (test > ROM_TABLE || mask != 0), "only successful fast path skips dispatch");
    check(cpu.S == 0x1ff && cpu.host_return_valid && cpu.PB == 0 &&
          cpu.A == 0x81 && cpu._flag_N && ram[0x40] == 1 && ram[0x1fe] == 2 &&
          ram[0x1ff] == 0x81 && g_sr_current_guest_block == 0x8120, "exact state after one return");
    check(g_cpu_return_scope == &outer && !g_tailcall_context_valid &&
          !g_sr_paired_tail_driver && g_recomp_stack_top == 1, "parent ownership retained");
    if (test == PENDING_UNWIND) check(g_cpu_owned_unwind_scope == &outer, "outer unwind token preserved");
    cpu_return_scope_end(&outer);
    RecompStackPop();
    g_sr_runner_event_mask = 0;
}

static void boundaries(void) {
    CpuState cpu = {0};
    cpu.ram = ram;
    cpu.S = 0x1fd;
    check(!sr_can_elide_indexed_call(&cpu, 0), "requires a live caller");
    RecompStackPush(NULL);
    check(sr_can_elide_indexed_call(&cpu, 0x1ffe) && sr_can_elide_indexed_call(&cpu, 0xfffe) &&
          !sr_can_elide_indexed_call(&cpu, 0x1fff) && !sr_can_elide_indexed_call(&cpu, 0xffff) &&
          !sr_can_elide_indexed_call(&cpu, 0x2100) && !sr_can_elide_indexed_call(&cpu, 0x6000),
          "table must be two ordinary bytes");
    cpu.S = 0xffff;
    check(!sr_can_elide_indexed_call(&cpu, 0), "no wrapping frame");
    cpu.S = 0x1fd;
    PairedTailDriver parent = {NULL, &cpu, cpu.S, 1, g_recomp_stack_top};
    g_sr_paired_tail_owner = &parent;
    check(!sr_can_elide_indexed_call(&cpu, 0), "adopted transfer still unwinding");
    g_sr_paired_tail_owner = NULL;
    g_sr_paired_tail_driver = &parent;
    cpu.S = 0x1ff;
    tried = visited = 0;
    int result = sr_call_indexed_guarded(&cpu, 0x210, 0x8100, 0x1fe, try_return);
    check(result == RECOMP_RETURN_TAILCALL && !g_recomp_stack_top && !tried && !visited &&
          !g_cpu_return_scope && g_sr_paired_tail_driver == &parent &&
          g_tailcall_pc24 == 0x8102 && g_tailcall_miss_s == 0x1fd &&
          cpu_take_tailcall_return_context(NULL, NULL), "matching driver must receive the handoff");
    g_sr_paired_tail_driver = NULL;
}

/* A plain request can pass its exact context up to the existing driver.
 * A displaced token instead forces a new install, even for equal contents. */
enum Handoff { PLAIN, OBSERVED, REPLACED, NATIVE, ADOPTED, FOOTER, ABORTED };

static RecompReturn footer(CpuState *cpu) {
    check(g_tailcall_context.physical_footer && cpu->PB == 0x80 && !cpu->host_return_valid,
          "physical continuation preserves live transport");
    ++cpu->A;
    return RECOMP_RETURN_NORMAL;
}

static void handoff(enum Handoff test) {
    CpuState cpu = {0};
    cpu.ram = ram;
    cpu.S = 0x1fd;
    cpu.PB = 0x80;
    cpu.host_return_valid = 1;
    PairedTailDriver owner = {NULL, &cpu, cpu.S, 1, g_recomp_stack_top};
    g_sr_paired_tail_driver = &owner;
    if (test == OBSERVED) g_sr_runner_event_mask = SR_EVENT_MASK_DYNAMIC_DISPATCH;
    if (test == ADOPTED) cpu.S -= 2;
    const uint16 entry_s = cpu.S;
    uint32 entry = sr_function_enter_unnamed(&cpu, 0);
    check(entry == (0x10000u | entry_s), "HLE activation has a paired return");
    cpu.host_return_valid = 0;
    int queued;
    if (test == NATIVE)
        queued = cpu_hle_native_continuation_leaf_request(&cpu, 0x8102, child, 0x8800);
    else if (test == FOOTER)
        queued = cpu_hle_physical_footer_request(&cpu, 0x8102, footer, 0x8800);
    else
        queued = cpu_hle_tailcall_request(0x8102, 0x8800);
    uint64 token = sr_tailcall_context_token();
    check(queued && token && g_hle_tail_request_depth == 1 &&
          cpu_finish_hle_threaded_return(&cpu, RECOMP_RETURN_TAILCALL, cpu.S, 1) == RECOMP_RETURN_TAILCALL &&
          g_hle_tail_request_depth == 1, "another depth cannot take the pending request");
    RecompStackPop();
    if (test == ADOPTED) cpu.S += 2;
    if (test == REPLACED) cpu_tailcall_inherit_return_context(cpu.S, 1);
    uint64 before = sr_tailcall_context_token();
    RecompReturn result = test == ABORTED ? RECOMP_RETURN_NORMAL : RECOMP_RETURN_TAILCALL;
    RecompReturn expected = test == FOOTER ? RECOMP_RETURN_NORMAL : result;
    check(cpu_finish_hle_threaded_return(&cpu, result, entry_s, 1) == expected &&
          !g_hle_tail_request_depth && !g_recomp_stack_top && g_sr_paired_tail_driver == &owner &&
          cpu.PB == 0x80 && !cpu.host_return_valid && cpu.S == 0x1fd,
          "HLE completion consumes only its own request");
    if (test == ABORTED || test == FOOTER) {
        check(!sr_tailcall_context_token() && cpu.A == (test == FOOTER),
              "only a physical completion invokes the footer once");
    } else {
        check((test == REPLACED ? before != token && sr_tailcall_context_token() == before + 1
                                 : sr_tailcall_context_token() == token) &&
              g_tailcall_pc24 == 0x8102 && g_tailcall_src24 == 0x8800 && g_tailcall_miss_s == cpu.S,
              "reuse only the request's own token");
        check(sr_take_dispatch_leaf(&cpu, 0x8102) == (test == NATIVE ? child : NULL),
              "preserve exact native target selection");
        uint16 stack = 0;
        uint8 hrv = 0;
        check(cpu_take_tailcall_entry_context(&cpu, &stack, &hrv) && hrv == 1 && stack == cpu.S &&
              cpu.host_return_valid == (test != NATIVE) && !sr_tailcall_context_token(),
              "driver observes correct live transport once");
    }
    g_sr_runner_event_mask = 0;
    g_sr_paired_tail_driver = NULL;
}

/* The first jump installs a driver. A computed jump back to the original
 * body must keep it alive until it runs the final cross-bank transfer. */
static const SrPromoted cycle_entry;

static RecompReturn cycle_end(CpuState *cpu) {
    const uint32 entry = sr_function_enter_unnamed(cpu, 0);
    check(entry == 0x101fcu && cpu->PB == 1 && g_recomp_stack_top == 1,
          "promoted cycle transfers the original frame to the far target");
    ++cpu->Y;
    return sr_return_plain_long(cpu, entry, 0x018800, NULL);
}

static int cycle_back(CpuState *cpu, uint8 *sp) {
    (void)sp;
    static const SrPromotedTarget targets[] = {{0x8600, &cycle_entry}};
    static const SrPromotedTable table = {1, targets};
    return sr_promoted_jump(cpu, 0x8600, 0x8700, &table);
}

static int cycle_start(CpuState *cpu, uint8 *sp) {
    (void)sp;
    static const SrPromoted next = {.body = cycle_back, .pc_flags = 0x8700};
    if (++cpu->X == 1) return sr_promoted_goto(&next);
    return sr_promoted_far(cpu, cycle_end, 0x018800);
}

static const SrPromoted cycle_entry = {.body = cycle_start, .pc_flags = 0x8600};

static void promoted_cycle(void) {
    CpuState cpu = {.ram = ram, .S = 0x1fc, .host_return_valid = 1};
    const uint32 entry = sr_function_enter_unnamed(&cpu, 0);
    const int result = sr_promoted_run(&cpu, entry, &cycle_entry);
    check(result == -1 - (int)RECOMP_RETURN_NORMAL && cpu.X == 2 && cpu.Y == 1 && cpu.S == 0x1ff,
          "promoted cycle completes its far transfer before returning");
    check(!g_sr_paired_tail_driver && !g_sr_paired_tail_owner && !g_tailcall_context_valid &&
          !g_recomp_stack_top, "promoted cycle releases its driver and activation");
}

int main(void) {
    static const uint8 rom[0x8000] = {[0x100] = 0xfc, [0x300] = 2, [0x301] = 0x81};
    g_rom = rom;
    for (int i = PLAIN; i <= ABORTED; ++i) handoff((enum Handoff)i);
    script_tests();
    boundaries();
    for (int i = STACK_TABLE; i <= NO_HELPER; ++i) run((enum Scenario)i, 0);
    run(STACK_TABLE, SR_EVENT_MASK_DYNAMIC_DISPATCH);
    run(STACK_TABLE, SR_EVENT_MASK_MEMORY_WRITE);
    run(STACK_TABLE, SR_EVENT_MASK_EXECUTION_BLOCK);
    run(STACK_TABLE, SR_EVENT_MASK_REGISTER_ACCESS);
    run(STACK_TABLE, SR_EVENT_MASK_RECOMP_FUNCTION);
    promoted_cycle();
    return failures != 0;
}
