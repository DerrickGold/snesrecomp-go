/* Compare a conditional public wrapper to the same handoff made directly
 * from a generated script. The VM stack already contains PHX; JSR. */
enum ScriptCase {
    SCRIPT_NORMAL, SCRIPT_NORMAL_MOVED, SCRIPT_NORMAL_ADJUSTED, SCRIPT_NORMAL_PENDING,
    SCRIPT_DECLINE, SCRIPT_DECLINE_WRITES, SCRIPT_PARK, SCRIPT_SKIP, SCRIPT_UNWIND,
    SCRIPT_TAIL, SCRIPT_THREAD_TAIL, SCRIPT_DECLINE_TAIL, SCRIPT_NATIVE,
    SCRIPT_CHANGED_MX, SCRIPT_CHANGED_DB, SCRIPT_CHANGED_PB, SCRIPT_CHANGED_D,
    SCRIPT_CHANGED_DECIMAL, SCRIPT_CHANGED_HRV, SCRIPT_CHANGED_FRAME,
    SCRIPT_REPLACED, SCRIPT_OBSERVED, SCRIPT_MIRRORED, SCRIPT_ADOPT, SCRIPT_REPEAT,
    SCRIPT_CHAIN, SCRIPT_CHAIN_DECLINE, SCRIPT_CHAIN_REJOIN, SCRIPT_CHAIN_PARK,
    SCRIPT_CHAIN_WATCH, SCRIPT_CHAIN_REPLACED,
    SCRIPT_CHAIN_NATIVE, SCRIPT_CHAIN_FRAME
};
enum { SCRIPT_REPEATS = 33 };
static enum ScriptCase script_case;
static unsigned script_predicates, script_wrappers, script_invocations;

static bool script_ready(CpuState *cpu, RecompCompiledEntry e) {
    check(e.entry_pc24 == 0x8130 && !e.compiled_m && !e.compiled_x &&
          g_recomp_stack_top == 2 && g_cpu_entry_s[1] == 0x1fd && g_cpu_entry_hrv[1] == 1 &&
          g_cpu_return_scope && g_cpu_return_scope->previous == &outer &&
          g_cpu_return_scope->continuation == 0x8103 &&
          g_cpu_return_scope->caller_stack_limit == 0x210 &&
          g_sr_paired_tail_driver && g_sr_paired_tail_driver->entry_stack == cpu->S &&
          g_sr_paired_tail_driver->activation_depth == 1 && cpu->host_return_valid,
          "script predicate receives the actual generated entry contract");
    ++script_predicates;
    if (script_case >= SCRIPT_CHAIN) {
        check(!g_tailcall_context_valid && !g_hle_tail_request_depth,
              "each bound entry consumes exactly one pending request");
        if (script_case == SCRIPT_CHAIN)
            check(sr_script_available(cpu, 23) && !sr_script_available(cpu, 24),
                  "bound successors reuse a single dispatch depth");
    }
    if (script_case == SCRIPT_DECLINE_WRITES ||
        (script_case == SCRIPT_CHAIN_DECLINE && script_predicates == 2)) {
        /* The public predicate has no purity contract. Its false arm gets
         * the original entry context AND the current, modified CPU. */
        cpu->Y = 0x1234;
        ++cpu->ram[0x41];
        --cpu->S;
        cpu->host_return_valid = 0;
        return false;
    }
    if (script_case == SCRIPT_REPEAT) {
        check(!g_tailcall_context_valid && sr_script_available(cpu, 23) &&
              !sr_script_available(cpu, 24), "predicate runs at exactly one dispatch depth");
        return !(cpu->ram[0x40] & 1);
    }
    return script_case != SCRIPT_DECLINE && script_case != SCRIPT_DECLINE_TAIL;
}

static RecompReturn script_body(CpuState *cpu, RecompCompiledEntry e) {
    ++cpu->ram[0x40];
    cpu_trace_block(cpu, e.entry_pc24);
    switch (script_case) {
    case SCRIPT_NORMAL_MOVED:
        /* The ordinary call boundary must restore the original stack. */
        return RECOMP_RETURN_NORMAL;
    case SCRIPT_NORMAL_ADJUSTED:
        g_cpu_return_scope->adjusted_return = 1;
        cpu->S += 4;
        return RECOMP_RETURN_NORMAL;
    case SCRIPT_NORMAL_PENDING:
        /* Even a balanced normal return must cancel a stale request. */
        check(cpu_hle_tailcall_request(0x8102, 0x8140), "pending request before normal return");
        cpu->S += 2;
        return RECOMP_RETURN_NORMAL;
    case SCRIPT_CHAIN:
    case SCRIPT_CHAIN_DECLINE:
    case SCRIPT_CHAIN_REJOIN:
    case SCRIPT_CHAIN_PARK:
    case SCRIPT_CHAIN_WATCH:
    case SCRIPT_CHAIN_REPLACED:
    case SCRIPT_CHAIN_NATIVE:
    case SCRIPT_CHAIN_FRAME:
        if (script_predicates > (script_case == SCRIPT_CHAIN ? SCRIPT_REPEATS : 1u)) {
            if (script_case == SCRIPT_CHAIN_REJOIN) {
                check(cpu_hle_tailcall_request(0x8102, 0x8141), "compiled successor queued");
                return RECOMP_RETURN_TAILCALL;
            }
            if (script_case == SCRIPT_CHAIN_PARK) return RECOMP_RETURN_PARKED_WAIT;
            cpu->S += 2;
            return RECOMP_RETURN_NORMAL;
        }
        if (script_case == SCRIPT_CHAIN_WATCH) g_sr_runner_event_mask = SR_EVENT_MASK_MEMORY_WRITE;
        if (script_case == SCRIPT_CHAIN_FRAME) ++cpu->ram[0x1fe];
        if (script_case == SCRIPT_CHAIN_NATIVE) {
            check(cpu_hle_native_continuation_leaf_request(cpu, 0x8130, child, 0x8140),
                  "one-use native leaf overrides the next bound entry");
        } else {
            check(cpu_hle_tailcall_request(0x8130, 0x8140), "chain queues one public target");
            if (script_case == SCRIPT_CHAIN_REPLACED) cpu_tailcall_inherit_return_context(cpu->S, 1);
        }
        return RECOMP_RETURN_TAILCALL;
    case SCRIPT_REPEAT:
        check(cpu_hle_tailcall_request(cpu->ram[0x40] == SCRIPT_REPEATS ? 0x8102 : 0x8130, 0x8140),
              "repeat hook queues one ordinary tail");
        return RECOMP_RETURN_TAILCALL;
    case SCRIPT_NATIVE:
        check(cpu_hle_native_continuation_leaf_request(cpu, 0x8102, child, 0x8140),
              "native override queued");
        return RECOMP_RETURN_TAILCALL;
    case SCRIPT_TAIL:
    case SCRIPT_THREAD_TAIL:
    case SCRIPT_ADOPT:
    case SCRIPT_CHANGED_D:
    case SCRIPT_CHANGED_DECIMAL:
    case SCRIPT_CHANGED_HRV:
    case SCRIPT_CHANGED_PB:
    case SCRIPT_CHANGED_MX:
    case SCRIPT_CHANGED_DB:
    case SCRIPT_CHANGED_FRAME:
    case SCRIPT_REPLACED:
    case SCRIPT_OBSERVED:
    case SCRIPT_MIRRORED:
        if (script_case == SCRIPT_CHANGED_MX) cpu->m_flag = 1;
        if (script_case == SCRIPT_CHANGED_DB) ++cpu->DB;
        if (script_case == SCRIPT_CHANGED_PB) ++cpu->PB;
        if (script_case == SCRIPT_CHANGED_D) cpu->D = 0x100;
        if (script_case == SCRIPT_CHANGED_DECIMAL) cpu->_flag_D = 1;
        if (script_case == SCRIPT_CHANGED_HRV) cpu->host_return_valid = 0;
        if (script_case == SCRIPT_ADOPT) cpu->S = 0x210;
        if (script_case == SCRIPT_CHANGED_FRAME) ++cpu->ram[0x1fe];
        if (script_case == SCRIPT_OBSERVED) g_sr_runner_event_mask = SR_EVENT_MASK_MEMORY_WRITE;
        check(cpu_hle_tailcall_request(script_case == SCRIPT_MIRRORED ? 0x8166 : 0x8102, 0x8140),
              "script tail queued");
        if (script_case == SCRIPT_REPLACED) cpu_tailcall_inherit_return_context(cpu->S, 1);
        return RECOMP_RETURN_TAILCALL;
    case SCRIPT_PARK:
        cpu->S -= 2;
        cpu->PB = 3;
        return RECOMP_RETURN_PARKED_WAIT;
    case SCRIPT_SKIP:
        return RECOMP_RETURN_SKIP_2;
    case SCRIPT_UNWIND:
        return RECOMP_RETURN_OWNED_UNWIND;
    default:
        cpu->A = 0xa123;
        cpu->S += 2;
        return RECOMP_RETURN_NORMAL;
    }
}

static RecompReturn script_decoded(CpuState *cpu, uint32 context) {
    check(context == 0x101fd && g_recomp_stack_top == 2 && g_cpu_entry_s[1] == 0x1fd &&
          g_cpu_entry_hrv[1] == 1 && !g_tailcall_context_valid,
          "decline continues in the original activation with its entry context");
    if (script_case == SCRIPT_DECLINE_WRITES || script_case == SCRIPT_CHAIN_DECLINE) {
        check(cpu->Y == 0x1234 && cpu->ram[0x41] == 1 && cpu->S == 0x1fc &&
              !cpu->host_return_valid, "decoded arm retains predicate writes exactly once");
        ++cpu->S;
        cpu->host_return_valid = 1;
    }
    body(cpu);
    if (script_case == SCRIPT_REPEAT)
        return sr_indirect_tail_transfer(cpu, context, 0x8130, 0x8131);
    if (script_case == SCRIPT_DECLINE_TAIL)
        return sr_indirect_tail_transfer(cpu, context, 0x8102, 0x8131);
    return sr_return_plain(cpu, context, 0x8131, NULL);
}

static RecompReturn script_wrapper(CpuState *cpu) {
    ++script_wrappers;
    if (script_case == SCRIPT_REPEAT)
        check(cpu->PB == 0 && cpu->S == 0x1fd && !cpu->host_return_valid &&
              g_tailcall_context_valid && g_tailcall_context.entry_stack == 0x1fd &&
              g_tailcall_context.inherited_hrv == 1 && !g_tailcall_context.native_leaf &&
              !g_tailcall_context.native_leaf_pc && !g_tailcall_context.preserve_live_transport,
              "public prologue sees a prepared owner without a pending selector");
    const uint32 context = sr_function_enter_unnamed(cpu, 0);
    if (script_case == SCRIPT_REPEAT)
        check(context == 0x101fd && !g_tailcall_context_valid && cpu->host_return_valid == 1 &&
              sr_script_available(cpu, 23) && !sr_script_available(cpu, 24),
              "repeated dispatch consumes the token at exactly one dispatch depth");
    const RecompCompiledEntry e = {0x8130, 0, 0};
    if (!script_ready(cpu, e)) return script_decoded(cpu, context);
    RecompReturn result = script_body(cpu, e);
    RecompStackPop();
    if (script_case == SCRIPT_THREAD_TAIL || script_case >= SCRIPT_REPEAT)
        return cpu_finish_hle_threaded_return(cpu, result, (uint16)context, (uint8)(context >> 16));
    return cpu_finish_hle_return(cpu, result, (uint16)context, (uint8)(context >> 16));
}

static bool script_invoke(CpuState *cpu, uint32 target, RecompReturn *result) {
    ++script_invocations;
    const RecompCompiledEntry entry = {target, 0, 0};
    if (!script_ready(cpu, entry)) return false;
    *result = script_body(cpu, entry);
    return true;
}

/* Hash on bit 4. Bind only the public root. Slot zero rejoins the script. */
static const SrScriptBinding script_binding = {script_wrapper, script_ready, script_body, script_decoded, script_invoke};
static const SrScriptRoute script_slots[] = {{0x07008102u, 0}, {0x8130u, 0x01000002u}};
static const SrScriptRoutes script_routes = {script_slots, 1u << 27, 31, &script_binding, 1, false};

enum ScriptRouteCase {
    ROUTE_PLAIN = 10, ROUTE_MOVED, ROUTE_MISSING, ROUTE_ALIAS, ROUTE_BOUND, ROUTE_LEGACY,
    ROUTE_BAD_BINDING, ROUTE_WRONG_ENTRY, ROUTE_CONTINUATION, ROUTE_STALE_PC, ROUTE_STALE_ROW
};

static void script_paths(enum ScriptCase test) {
    script_case = test;
    CpuState reference = {0};
    int reference_result = 0;
    uint32 reference_block = 0;
    uint64 wrapper_serials = 0;
    for (int path = 0; path <= ROUTE_STALE_ROW; ++path) {
        /* Only the older, explicitly authorized HLE helpers require purity. */
        if (test == SCRIPT_DECLINE_WRITES && (path == 2 || path == 3)) continue;
        script_predicates = script_wrappers = script_invocations = 0;
        ram[0x41] = 0;
        CpuState cpu = {0};
        cpu.ram = ram;
        cpu.S = 0x1fd;
        cpu.host_return_valid = 1;
        ram[0x40] = 0;
        ram[0x1fe] = 2; ram[0x1ff] = 0x81;
        ram[0x200] = 0xcd; ram[0x201] = 0xab;
        RecompStackPush(NULL);
        cpu_return_scope_begin(&outer, &cpu, 0x9000, 0x210, 2);
        g_sr_current_guest_block = 0;
        int result;
        if (!path) {
            CpuReturnScope scope;
            cpu_return_scope_begin(&scope, &cpu, 0x8103, 0x210, 2);
            RecompReturn r = cpu_dispatch_paired_tail_from(&cpu, 0x8130, cpu.S, 1, 0x8100);
            result = sr_call_leave(&cpu, &scope, r, 0x1ff);
            reference = cpu;
            reference_result = result;
            reference_block = g_sr_current_guest_block;
        } else if (path == 1) {
            result = sr_script_resume(&cpu, 0x8130, 0x8100, 0x210, 0x8100);
        } else if (path >= 4) {
            /* Ordinary entry, tail entry, missing or aliased outputs and
             * dynamically observed dispatch. No speculative predicate. */
            uint32 target = 0xf00d, site = 0xface;
            if (path == 8) g_sr_runner_event_mask = SR_EVENT_MASK_DYNAMIC_DISPATCH;
            if (path >= 9) {
                cpu.S += 2;
                check(sr_script_available(&cpu, 3), "admit script before root JSR");
                cpu.S -= 2;
                if (path == 9) {
                    result = sr_script_resume_checked(&cpu, 0x8130, 0x8100, 0x210, 0x8100,
                                                      &target, &site, 1);
                } else {
                    SrScriptBinding binding = script_binding;
                    SrScriptRoute slots[] = {script_slots[0], script_slots[1]};
                    SrScriptRoutes routes = script_routes;
                    routes.slots = slots;
                    routes.bindings = &binding;
                    if (path < ROUTE_BOUND) {
                        slots[1].row = 2;
                        routes.bindings = NULL;
                        routes.binding_count = 0;
                    }
                    switch (path) {
                    case ROUTE_MOVED: slots[0].row = 2; slots[1].row = 0; break;
                    case ROUTE_MISSING: slots[0].row = slots[1].row = g_dispatch_table_count; break;
                    case ROUTE_ALIAS: slots[0].tag ^= 0x800000; slots[1].tag ^= 0x800000; break;
                    case ROUTE_LEGACY: binding.invoke = NULL; break;
                    case ROUTE_BAD_BINDING: slots[1].row = 0x02000002u; break;
                    case ROUTE_WRONG_ENTRY: binding.entry = child; break;
                    case ROUTE_CONTINUATION: slots[1].tag |= 0x01000000u; break;
                    case ROUTE_STALE_PC: slots[1].tag ^= 0x800000; break;
                    case ROUTE_STALE_ROW: slots[1].row = 0x01000000u; break;
                    }
                    const uint64 before = g_tailcall_generated_serials;
                    SrScriptExit out = {target, site, 123};
                    result = sr_script_resume_routed(&cpu, 0x8130, 0x8100, 0x210, 0x8100,
                                                     &out, 1, &routes);
                    target = out.target;
                    site = out.site;
                    const uint64 serials = g_tailcall_generated_serials - before;
                    if (path == ROUTE_PLAIN) wrapper_serials = serials;
                    check(serials == wrapper_serials && script_wrappers == (path != ROUTE_BOUND && path != ROUTE_LEGACY) &&
                          script_invocations == (path == ROUTE_BOUND),
                          "only a matching public binding bypasses the wrapper with identical serials");
                    const int rejoin = path == ROUTE_PLAIN || path >= ROUTE_BOUND;
                    check(out.ordinal == (result == -3 ? (rejoin ? 7u : 0u) : 123u),
                          "only exact, clean, live registry matches authorize a rejoin");
                }
            } else {
                result = sr_script_resume_next(&cpu, 0x8130, path == 5 ? 0x8201 : 0x8100,
                                               0x210, 0x8100, path == 6 ? NULL : &target,
                                               path == 7 ? &target : &site);
            }
            check(script_predicates == 1, "public predicate runs exactly once");
            if ((path < 6 || path >= 9) && (test == SCRIPT_TAIL || test == SCRIPT_THREAD_TAIL ||
                             test == SCRIPT_DECLINE_TAIL)) {
                check(result == -3 && target == 0x8102 &&
                      site == (test == SCRIPT_DECLINE_TAIL ? 0x8131u : 0x8140u) &&
                      ram[0x40] == 1 && cpu.S == 0x1fd && cpu.host_return_valid == 1 &&
                      g_recomp_stack_top == 1 && g_cpu_return_scope == &outer &&
                      !g_sr_paired_tail_driver && !g_tailcall_context_valid &&
                      !g_hle_tail_request_depth && sr_script_available(&cpu, 1),
                      "real wrapper and decoded fallback both permit a plain successor");
                if (result == -3) result = sr_script_resume(&cpu, target, site, 0x210, 0x8100);
            } else {
                check(result != -3 && target == 0xf00d && site == 0xface,
                      "opaque exits finish without handing off transient state");
            }
        } else {
            CpuState before = cpu;
            g_cpu_entry_s[1] = 0x123;
            g_cpu_entry_hrv[1] = 0;
            uint32 target = 0xf00d, site = 0xface;
            result = path == 2
                ? sr_script_hle(&cpu, 0x8130, 0x8100, 0x210, script_ready, script_body)
                : sr_script_hle_next(&cpu, 0x8130, 0x8100, 0x210, script_ready, script_body,
                                     &target, &site);
            if (path == 3 && (test == SCRIPT_TAIL || test == SCRIPT_THREAD_TAIL)) {
                check(result == -3 && target == 0x8102 && site == 0x8140 &&
                      g_sr_current_guest_block == 0x8130 && ram[0x40] == 1 &&
                      cpu.S == 0x1fd && cpu.host_return_valid == 1 &&
                      g_recomp_stack_top == 1 && g_cpu_return_scope == &outer &&
                      !g_sr_paired_tail_driver && !g_tailcall_context_valid &&
                      !g_hle_tail_request_depth && sr_script_available(&cpu, 1),
                      "certified script successor retains the prepared call exactly once");
                if (result == -3) result = sr_script_resume(&cpu, target, site, 0x210, 0x8100);
            } else {
                check(result != -3 && target == 0xf00d && site == 0xface,
                      "no successor on a non-plain transfer");
            }
            if (test == SCRIPT_DECLINE || test == SCRIPT_DECLINE_TAIL) {
                check(result == -2 && !memcmp(&cpu, &before, sizeof cpu) &&
                      g_cpu_entry_s[1] == 0x123 && !g_cpu_entry_hrv[1] && !ram[0x40] &&
                      g_recomp_stack_top == 1 && g_cpu_return_scope == &outer &&
                      !g_sr_paired_tail_driver && !g_tailcall_context_valid,
                      "declined hook leaves no child or committed effects");
                result = sr_script_resume(&cpu, 0x8130, 0x8201, 0x210, 0x8100);
            }
        }
        if (test <= SCRIPT_NORMAL_PENDING)
            check(result == -1 && cpu.S == (test == SCRIPT_NORMAL_ADJUSTED ? 0x201 : 0x1ff),
                  "normal exit restores S unless guest cleanup adjusted the frame");
        check(result == reference_result && !memcmp(&cpu, &reference, sizeof cpu) &&
              ram[0x40] == 1 + (test >= SCRIPT_TAIL) && g_sr_current_guest_block == reference_block,
              "script matches original wrapper on all exits");
        check(g_recomp_stack_top == 1 && g_cpu_return_scope == &outer &&
              !g_sr_paired_tail_driver && !g_tailcall_context_valid && !g_hle_tail_request_depth &&
              ram[0x1fe] == 2 + (test == SCRIPT_CHANGED_FRAME) && ram[0x1ff] == 0x81 &&
              ram[0x200] == 0xcd && ram[0x201] == 0xab,
              "only the child frame is released");
        g_sr_runner_event_mask = 0;
        cpu_return_scope_end(&outer);
        RecompStackPop();
    }
}

/* Alternate the same wrapper's two arms under a single guest return.
 * A stale predicate, selector or recursion frame would change this chain. */
static void script_repeat(void) {
    CpuState reference = {0};
    script_case = SCRIPT_REPEAT;
    for (int path = 0; path < 3; ++path) {
        CpuState cpu = {0};
        cpu.ram = ram;
        cpu.S = 0x1fd;
        cpu.host_return_valid = 1;
        ram[0x40] = 0;
        ram[0x1fe] = 2; ram[0x1ff] = 0x81;
        script_predicates = script_wrappers = 0;
        RecompStackPush(NULL);
        cpu_return_scope_begin(&outer, &cpu, 0x9000, 0x210, 2);
        PairedTailDriver parent = {NULL, &cpu, 0x210, 1, 0};
        g_sr_paired_tail_driver = &parent;
        if (!path) {
            check(sr_script_resume(&cpu, 0x8130, 0x8100, 0x210, 0x8100) == -1,
                  "ordinary dispatcher completes repeated script");
            reference = cpu;
        } else {
            uint32 target = 0x8130, site = 0x8100;
            for (unsigned step = 1; step <= SCRIPT_REPEATS + 1; ++step) {
                int status;
                if (path == 2) {
                    SrScriptExit out = {target, site, 123};
                    status = sr_script_resume_routed(&cpu, target, site, 0x210, 0x8100, &out, 0,
                                                     &script_routes);
                    target = out.target;
                    site = out.site;
                    check(!script_wrappers && out.ordinal == (step > SCRIPT_REPEATS ? 123u :
                          step == SCRIPT_REPEATS ? 7u : 0u), "bound repeats rejoin only at the last tail");
                } else {
                    status = sr_script_resume_next(&cpu, target, site, 0x210, 0x8100, &target, &site);
                }
                check(g_sr_paired_tail_driver == &parent && !g_sr_paired_tail_owner &&
                      g_cpu_return_scope == &outer && g_recomp_stack_top == 1 &&
                      !g_tailcall_context_valid && !g_hle_tail_request_depth &&
                      sr_script_available(&cpu, 24),
                      "single dispatch returns ownership without leaking depth");
                if (step > SCRIPT_REPEATS) {
                    check(status == -1 && !memcmp(&reference, &cpu, sizeof cpu),
                          "single-entry and ordinary dispatch produce identical CPU results");
                    break;
                }
                check(status == -3 && target == (step == SCRIPT_REPEATS ? 0x8102u : 0x8130u) &&
                      site == (step % 2 ? 0x8140u : 0x8131u) && script_predicates == step &&
                      ram[0x40] == step && cpu.S == 0x1fd && cpu.host_return_valid == 1,
                      "repeated predicate and selected arm run exactly once per transfer");
                if (status != -3) break;
            }
        }
        check(script_predicates == SCRIPT_REPEATS && ram[0x40] == SCRIPT_REPEATS + 1 &&
              cpu.S == 0x1ff && ram[0x1fe] == 2 && ram[0x1ff] == 0x81 &&
              g_sr_current_guest_block == 0x8120, "one final RTS and unchanged return bytes");
        g_sr_paired_tail_driver = NULL;
        cpu_return_scope_end(&outer);
        RecompStackPop();
    }
}

/* A compiled-only route may consume exact public successors under the
 * original driver. Compare state and serial allocation with the ordinary
 * dispatcher, including one-use native selections and replaced requests. */
static void script_chain(enum ScriptCase test) {
    script_case = test;
    SrScriptRoutes routes = script_routes;
    routes.compiled_only = true;
    CpuState reference = {0};
    uint64 serials = 0;
    for (int routed = 0; routed <= 1; ++routed) {
        CpuState cpu = {0};
        cpu.ram = ram;
        cpu.S = 0x1fd;
        cpu.host_return_valid = 1;
        ram[0x40] = ram[0x41] = 0;
        ram[0x1fe] = 2; ram[0x1ff] = 0x81;
        script_predicates = script_wrappers = script_invocations = 0;
        RecompStackPush(NULL);
        cpu_return_scope_begin(&outer, &cpu, 0x9000, 0x210, 2);
        const uint64 before = g_tailcall_generated_serials;
        SrScriptExit out = {0xf00d, 0xface, 123};
        const int result = routed
            ? sr_script_resume_routed(&cpu, 0x8130, 0x8100, 0x210, 0x8100, &out, 0, &routes)
            : sr_script_resume(&cpu, 0x8130, 0x8100, 0x210, 0x8100);
        const unsigned entries = test == SCRIPT_CHAIN ? SCRIPT_REPEATS + 1u :
                                 test == SCRIPT_CHAIN_NATIVE ? 1u : 2u;
        const unsigned prepared = !routed ? 0u : test <= SCRIPT_CHAIN_PARK ? entries : 1u;
        check(script_predicates == entries && script_invocations == prepared &&
              script_wrappers == entries - prepared && ram[0x41] == (test == SCRIPT_CHAIN_DECLINE),
              "only a clean accepted request directly invokes the next predicate");
        if (routed && test == SCRIPT_CHAIN_REJOIN) {
            check(result == -3 && out.target == 0x8102 && out.site == 0x8141 && out.ordinal == 7 &&
                  cpu.S == 0x1fd && cpu.host_return_valid && ram[0x40] == 2,
                  "only the last exact tail releases the live continuation");
            body(&cpu);
            cpu.S += 2;
        } else {
            check(result == (test == SCRIPT_CHAIN_PARK ? RECOMP_RETURN_PARKED_WAIT : -1) &&
                  out.target == 0xf00d && out.site == 0xface && out.ordinal == 123,
                  "ordinary and parked exits leave no caller continuation");
        }
        check(cpu.S == (test == SCRIPT_CHAIN_PARK ? 0x1fd : 0x1ff) &&
              ram[0x40] == (test == SCRIPT_CHAIN ? entries : test == SCRIPT_CHAIN_REJOIN ? 3u : 2u) &&
              g_cpu_return_scope == &outer && g_recomp_stack_top == 1 && !g_sr_paired_tail_owner &&
              !g_sr_paired_tail_driver && !g_tailcall_context_valid && !g_hle_tail_request_depth,
              "public chain completes once without releasing an unrelated continuation");
        if (!routed) {
            reference = cpu;
            serials = g_tailcall_generated_serials - before;
        } else {
            check(!memcmp(&cpu, &reference, sizeof cpu) && g_tailcall_generated_serials - before == serials,
                  "chaining preserves the exact live CPU and ordinary token allocation");
        }
        g_sr_runner_event_mask = 0;
        cpu_return_scope_end(&outer);
        RecompStackPop();
    }
}

static void script_adoption(bool bound) {
    CpuState cpu = {0};
    cpu.ram = ram;
    cpu.S = 0x1fd;
    cpu.host_return_valid = 1;
    ram[0x40] = 0;
    ram[0x1fe] = 2; ram[0x1ff] = 0x81;
    RecompStackPush(NULL);
    cpu_return_scope_begin(&outer, &cpu, 0x9000, 0x210, 2);
    PairedTailDriver parent = {NULL, &cpu, 0x210, 1, 0};
    g_sr_paired_tail_driver = &parent;
    script_case = SCRIPT_ADOPT;
    script_predicates = script_wrappers = 0;
    SrScriptExit out = {0xf00d, 0xface, 123};
    const int result = bound
        ? sr_script_resume_routed(&cpu, 0x8130, 0x8100, 0x210, 0x8100, &out, 0, &script_routes)
        : sr_script_resume_next(&cpu, 0x8130, 0x8100, 0x210, 0x8100, &out.target, &out.site);
    check(script_wrappers == !bound && script_predicates == 1 && out.ordinal == 123 &&
          result == RECOMP_RETURN_TAILCALL && out.target == 0xf00d && out.site == 0xface &&
          cpu.S == 0x210 && ram[0x40] == 1 && g_recomp_stack_top == 1 &&
          g_cpu_return_scope == &outer && g_sr_paired_tail_driver == &parent &&
          g_sr_paired_tail_owner == &parent && g_tailcall_context_valid &&
          g_tailcall_context.entry_stack == 0x210 && g_tailcall_pc24 == 0x8102,
          "adopted tail remains live for its original driver");
    sr_tail_drop_context();
    g_sr_paired_tail_driver = g_sr_paired_tail_owner = NULL;
    cpu_return_scope_end(&outer);
    RecompStackPop();
}

/* Real two-level JSR call as an oracle for a partially committed script. */
enum NestedCase {
    NEST_CONTINUE, NEST_REWRITE, NEST_BANK, NEST_NARROW, NEST_WATCH, NEST_ADOPT, NEST_PARK,
    NEST_SKIP_ONE, NEST_SKIP_TWO, NEST_UNWIND
};
static enum NestedCase nested_case;

static RecompReturn nested_decoded(CpuState *cpu, uint32 entry) {
    CpuReturnScope *inner = g_cpu_return_scope;
    check(entry == 0x101f9 && g_recomp_stack_top == 3 && g_cpu_entry_s[1] == 0x1fd &&
          g_cpu_entry_hrv[1] == 1 && inner && inner->continuation == 0x8313 &&
          inner->caller_stack_limit == 0x1fd && inner->previous &&
          inner->previous->continuation == 0x8103 && inner->previous->caller_stack_limit == 0x210 &&
          inner->previous->previous == &outer && g_sr_paired_tail_driver &&
          g_sr_paired_tail_driver->previous && g_sr_paired_tail_driver->previous->entry_stack == 0x1fd &&
          g_sr_paired_tail_driver->previous->activation_depth == 1,
          "opaque child sees both dispatch frames");
    cpu_trace_block(cpu, 0x8400);
    ++ram[0x41];
    cpu->X = 0x4321;
    if (nested_case == NEST_REWRITE || nested_case == NEST_BANK || nested_case == NEST_NARROW) {
        ram[0x1fc] = 0xfc;
        ram[0x1fd] = 0xff;
    }
    if (nested_case == NEST_BANK) cpu->DB = 3;
    if (nested_case == NEST_NARROW) cpu->x_flag = 1;
    if (nested_case == NEST_WATCH) g_sr_runner_event_mask = SR_EVENT_MASK_MEMORY_WRITE;
    if (nested_case == NEST_ADOPT) {
        cpu->S += 4; /* discard inner return and PHX, jump to the true owner */
        RecompReturn result = cpu_dispatch_paired_tail_from(cpu, 0x8500, (uint16)entry, 1, 0x8400);
        check(result == RECOMP_RETURN_TAILCALL &&
              g_sr_paired_tail_owner == g_sr_paired_tail_driver->previous,
              "outer driver accepts nonlocal child handoff");
        RecompStackPop();
        return result;
    }
    if (nested_case >= NEST_PARK) {
        RecompStackPop();
        if (nested_case == NEST_PARK) return RECOMP_RETURN_PARKED_WAIT;
        if (nested_case == NEST_SKIP_ONE) return RECOMP_RETURN_SKIP_1;
        if (nested_case == NEST_SKIP_TWO) return RECOMP_RETURN_SKIP_2;
        return RECOMP_RETURN_OWNED_UNWIND;
    }
    return sr_return_plain(cpu, entry, 0x8400, NULL);
}

static RecompReturn nested_child(CpuState *cpu) {
    return nested_decoded(cpu, sr_function_enter_unnamed(cpu, 0));
}

/* A public child can transfer to an entry that is also a compiled root.
 * Its return belongs to the child, not the root selector. */
static unsigned nested_wrappers, nested_predicates;

static bool nested_ready(CpuState *cpu, RecompCompiledEntry e) {
    ++nested_predicates;
    check(e.entry_pc24 == 0x8410 && !e.compiled_m && !e.compiled_x &&
          cpu->S == 0x1f9 && cpu->host_return_valid && g_recomp_stack_top == 3 &&
          g_cpu_entry_s[2] == cpu->S && g_cpu_entry_hrv[2] &&
          g_cpu_return_scope && g_cpu_return_scope->continuation == 0x8313 &&
          g_cpu_return_scope->previous && g_cpu_return_scope->previous->continuation == 0x8103 &&
          g_sr_paired_tail_driver && g_sr_paired_tail_driver->entry_stack == 0x1f9 &&
          g_sr_paired_tail_driver->previous && g_sr_paired_tail_driver->previous->entry_stack == 0x1fd,
          "nested predicate sees the real outer and inner frames");
    ++cpu->Y;
    return nested_case != NEST_BANK && nested_case != NEST_NARROW && nested_case != NEST_WATCH;
}

static RecompReturn nested_declined(CpuState *cpu, uint32 context) {
    check(context == 0x101f9 && cpu->Y == 1, "nested decline retains the predicate effect");
    if (nested_case == NEST_NARROW)
        return sr_indirect_tail_transfer(cpu, context, 0x8400, 0x8410);
    return nested_decoded(cpu, context);
}

static RecompReturn nested_body(CpuState *cpu, RecompCompiledEntry e) {
    if (nested_case == NEST_REWRITE) {
        /* First another exact binding, then a destination whose ordinal
         * belongs to the outer script. The child must finish both. */
        check(cpu_hle_tailcall_request(cpu->Y == 1 ? 0x8410 : 0x8400, e.entry_pc24),
              "nested ordinary tail requested");
        return RECOMP_RETURN_TAILCALL;
    }
    ++ram[0x41];
    cpu->X = 0x4321;
    cpu_trace_block(cpu, 0x8400);
    if (nested_case == NEST_ADOPT) {
        cpu->S += 4;
        check(cpu_hle_tailcall_request(0x8500, e.entry_pc24), "nested outer adoption requested");
        return RECOMP_RETURN_TAILCALL;
    }
    if (nested_case == NEST_PARK) return RECOMP_RETURN_PARKED_WAIT;
    if (nested_case == NEST_SKIP_ONE) return RECOMP_RETURN_SKIP_1;
    if (nested_case == NEST_SKIP_TWO) return RECOMP_RETURN_SKIP_2;
    if (nested_case == NEST_UNWIND) return RECOMP_RETURN_OWNED_UNWIND;
    cpu->S += 2;
    return RECOMP_RETURN_NORMAL;
}

static RecompReturn nested_wrapper(CpuState *cpu) {
    ++nested_wrappers;
    const uint32 context = sr_function_enter_unnamed(cpu, 0);
    const RecompCompiledEntry e = {0x8410, 0, 0};
    if (!nested_ready(cpu, e)) return nested_declined(cpu, context);
    RecompReturn result = nested_body(cpu, e);
    RecompStackPop();
    return cpu_finish_hle_threaded_return(cpu, result, (uint16)context, (uint8)(context >> 16));
}

static RecompReturn nested_suffix(CpuState *cpu) {
    const uint32 entry = sr_function_enter_unnamed(cpu, 0);
    check(entry == 0x101fd && g_recomp_stack_top == 2 &&
          cpu->S == 0x1fd - cpu->x_flag &&
          g_sr_current_guest_block == (nested_case == NEST_ADOPT ? 0x8400u : 0x8313u) &&
          g_cpu_return_scope && g_cpu_return_scope->previous == &outer,
          "suffix inherits the outer activation and live PLX width");
    ++ram[0x42];
    if (cpu->x_flag) {
        RecompStackPop();
        return RECOMP_RETURN_SKIP_1;
    }
    return sr_return_plain(cpu, entry, 0x8500, NULL);
}

static RecompReturn nested_outer(CpuState *cpu) {
    const uint32 entry = sr_function_enter_unnamed(cpu, 0);
    ram[cpu->S--] = (uint8)(cpu->X >> 8);
    ram[cpu->S--] = (uint8)cpu->X;
    int result = sr_call_indexed(cpu, (uint16)entry, 0x8310, 0x130);
    if (result >= 0) return (RecompReturn)result;
    cpu_trace_block(cpu, 0x8313);
    cpu->X = ram[++cpu->S];
    if (!cpu->x_flag) cpu->X |= (uint16)ram[++cpu->S] << 8;
    const uint16 sign = cpu->x_flag ? 0x80 : 0x8000;
    cpu->P = (uint8)((cpu->P & ~0x82u) | (cpu->X & sign ? 0x80 : !cpu->X ? 2 : 0));
    for (int i = 0; i < 4; ++i) {
        cpu->X = cpu->x_flag ? (uint8)(cpu->X + 1u) : (uint16)(cpu->X + 1u);
        cpu->_flag_N = !!(cpu->X & sign);
        cpu->_flag_Z = !cpu->X;
    }
    return sr_indirect_tail_transfer(cpu, entry, cpu_read16_bank_wrap(cpu, 0, 0x100 + cpu->X), 0x8318);
}

static bool nested_invoke(CpuState *cpu, uint32 target, RecompReturn *result) {
    const RecompCompiledEntry entry = {target, 0, 0};
    if (!nested_ready(cpu, entry)) return false;
    *result = nested_body(cpu, entry);
    return true;
}

static void nested_script_tests(bool hooked) {
    /* The child at 8410 can transfer to 8400, whose root ordinal is 7. */
    SrScriptBinding binding = {nested_wrapper, nested_ready, nested_body, nested_declined, nested_invoke};
    SrScriptRoute slots[] = {{0x07008400u, 5}, {0x8410u, 0x01000006u}};
    const SrScriptRoutes routes = {slots, 1u << 27, 31, &binding, 1, true};
    const uint16 target = hooked ? 0x8410 : 0x8400;
    for (int i = NEST_CONTINUE; i <= NEST_UNWIND; ++i) {
        nested_case = (enum NestedCase)i;
        CpuState reference = {0};
        int expected = 0;
        uint32 expected_block = 0;
        uint8 saved[8] = {0};
        for (int path = 0; path <= 5; ++path) {
            nested_wrappers = nested_predicates = 0;
            binding.invoke = path == 3 ? NULL : nested_invoke;
            slots[1].row = path == 5 ? 0x01000005u : 0x01000006u;
            CpuState cpu = {0};
            cpu.ram = ram;
            cpu.S = 0x1fd;
            cpu.X = 0x10;
            cpu.P = 0x41;
            cpu.host_return_valid = 1;
            ram[0x41] = ram[0x42] = 0;
            ram[0x140] = (uint8)target; ram[0x141] = 0x84;
            ram[0x100] = ram[0x114] = 0; ram[0x101] = ram[0x115] = 0x85;
            ram[0x1fe] = 2; ram[0x1ff] = 0x81;
            RecompStackPush(NULL);
            cpu_return_scope_begin(&outer, &cpu, 0x9000, 0x210, 2);
            if (!path) {
                expected = sr_script_resume(&cpu, 0x8300, 0x8100, 0x210, 0x8100);
                if (expected < 0) expected = -2;
                reference = cpu;
                expected_block = g_sr_current_guest_block;
                memcpy(saved, ram + 0x1f8, sizeof saved);
            } else {
                check(sr_script_available(&cpu, 3), "nested frame admitted");
                ram[0x1fc] = 0x10; ram[0x1fd] = 0;
                ram[0x1fa] = 0x12; ram[0x1fb] = 0x83;
                cpu.S = 0x1f9;
                const uint32 site = path & 1 ? 0x8310 : 0x8330;
                int result = path < 3
                    ? sr_script_child(&cpu, target, site, 0x8310, 0x210, 0x8100, 0x8300, 0x8318, 0x100, 4)
                    : sr_script_child_routed(&cpu, target, site, 0x8310, 0x210, 0x8100, 0x8300,
                                             0x8318, 0x100, 4, &routes);
                if (i <= NEST_REWRITE) {
                    check(result == -1 && cpu.S == 0x1fb && cpu.X == 0x4321 &&
                          !ram[0x42] && g_sr_current_guest_block == 0x8313,
                          "healthy child leaves live PHX for script");
                } else {
                    check(expected == result && !memcmp(&cpu, &reference, sizeof cpu) &&
                          expected_block == g_sr_current_guest_block && ram[0x42] == (i < NEST_PARK),
                          "cold suffix and unwind match ordinary indexed calls");
                }
                check(!memcmp(saved, ram + 0x1f8, sizeof saved), "nested return bytes and changed X preserved");
            }
            const unsigned calls = !hooked ? 0u : i == NEST_REWRITE ? 2u : 1u;
            check(nested_predicates == calls && cpu.Y == calls &&
                  nested_wrappers == (path != 3 && path != 4 ? calls : 0u),
                  "only exact nested bindings skip the wrapper and never skip the predicate");
            check(ram[0x41] == 1 && g_recomp_stack_top == 1 && g_cpu_return_scope == &outer &&
                  !g_sr_paired_tail_driver && !g_sr_paired_tail_owner && !g_tailcall_context_valid,
                  "opaque call runs once and retires both nested activations");
            g_sr_runner_event_mask = 0;
            cpu_return_scope_end(&outer);
            RecompStackPop();
        }
    }
}

/* A port-authorized leaf can inspect its own S/HRV while validating an
 * entry. It cannot use caller-local scope information to decide the result. */
static bool leaf_ready(CpuState *cpu, RecompCompiledEntry e) {
    const int top = g_recomp_stack_top;
    return e.entry_pc24 == 0x8150 && !e.compiled_m && !e.compiled_x &&
           top > 0 && g_cpu_entry_hrv[top - 1] == 1 && g_cpu_entry_s[top - 1] == cpu->S &&
           (!g_cpu_return_scope || cpu->S <= g_cpu_return_scope->entry_stack) &&
           sr_unobserved_wram(0) && cpu->X == 0x50;
}

static RecompReturn leaf_rts(CpuState *cpu, RecompCompiledEntry e) {
    cpu->A = cpu_read16(cpu, 0, cpu->X);
    ++cpu->ram[0x40];
    cpu->_flag_N = cpu->A >> 15;
    cpu->S += 2;
    cpu_trace_block(cpu, e.entry_pc24 + 5u);
    return RECOMP_RETURN_NORMAL;
}

#if defined(__unix__) || defined(__APPLE__)
#include <signal.h>
#include <sys/wait.h>
#include <unistd.h>

/* A port contract violation after a guest write must not fall through to
 * either a wide suffix or a replay of the leaf. Catch the expected abort
 * in a child process so the other cases can run without leaving dumps. */
enum LeafFault {
    LEAF_M, LEAF_X, LEAF_DIRECT_PAGE, LEAF_DECIMAL, LEAF_EMULATION,
    LEAF_DB, LEAF_PB, LEAF_HRV, LEAF_RAM, LEAF_STACK, LEAF_DEPTH, LEAF_RESULT
};
static enum LeafFault leaf_fault;
static volatile sig_atomic_t leaf_committed;

static void leaf_abort_signal(int sig) {
    _Exit(sig == SIGABRT && leaf_committed ? 77 : 1);
}

static RecompReturn invalid_leaf(CpuState *cpu, RecompCompiledEntry e) {
    leaf_rts(cpu, e);
    leaf_committed = 1;
    switch (leaf_fault) {
    case LEAF_M: cpu->m_flag = 1; break;
    case LEAF_X: cpu->x_flag = 1; break;
    case LEAF_DIRECT_PAGE: cpu->D = 0x100; break;
    case LEAF_DECIMAL: cpu->_flag_D = 1; break;
    case LEAF_EMULATION: cpu->emulation = 1; break;
    case LEAF_DB: cpu->DB ^= 0x80; break;
    case LEAF_PB: cpu->PB ^= 0x80; break;
    case LEAF_HRV: cpu->host_return_valid = 0; break;
    case LEAF_RAM: cpu->ram += 2; break;
    case LEAF_STACK: --cpu->S; break;
    case LEAF_DEPTH: RecompStackPush(NULL); break;
    case LEAF_RESULT: return RECOMP_RETURN_TAILCALL;
    }
    return RECOMP_RETURN_NORMAL;
}

static void leaf_violation_tests(CpuState *cpu) {
    for (int fault = LEAF_M; fault <= LEAF_RESULT; ++fault) {
        pid_t child = fork();
        if (child == 0) {
            if (signal(SIGABRT, leaf_abort_signal) == SIG_ERR) _Exit(2);
            leaf_fault = (enum LeafFault)fault;
            sr_script_leaf_rts(cpu, 0x8150, leaf_ready, invalid_leaf);
            _Exit(3);
        }
        int status;
        if (child < 0 || waitpid(child, &status, 0) != child ||
            !WIFEXITED(status) || WEXITSTATUS(status) != 77) {
            fprintf(stderr, "leaf fault case %d\n", fault);
            check(0, "invalid committed leaf must abort");
        }
    }
}
#endif

static void leaf_tests(void) {
    for (int nested = 0; nested < 2; ++nested) {
        CpuState reference = {0};
        for (int path = 0; path < 2; ++path) {
            CpuState cpu = {0};
            cpu.ram = ram;
            cpu.S = 0x1ff;
            RecompStackPush(NULL);
            cpu_return_scope_begin(&outer, &cpu, 0x9000, 0x210, 2);
            check(sr_script_available(&cpu, 3), "preflight admits short leaves");
            ram[0x40] = 0;
            ram[0x50] = 0x21; ram[0x51] = 0xb5;
            ram[0x1fe] = 2; ram[0x1ff] = 0x81;
            cpu.S -= 2;
            cpu.host_return_valid = 1;
            if (nested) {
                ram[0x1fc] = 0x12; ram[0x1fd] = 0xab;
                ram[0x1fa] = 0x12; ram[0x1fb] = 0x83;
                cpu.S -= 4;
            }
            g_sr_current_guest_block = 0;
            if (!path) {
                cpu.X = 0x50;
                check(sr_script_hle(&cpu, 0x8150, nested ? 0x8310 : 0x8100,
                                    nested ? 0x1fd : 0x210, leaf_ready, leaf_rts) == -1,
                      "full wrapper for short leaf completes");
                reference = cpu;
            } else {
                g_cpu_entry_s[1] = 0x777;
                g_cpu_entry_hrv[1] = 0;
                const CpuState before = cpu;
                check(sr_script_leaf_rts(&cpu, 0x8150, leaf_ready, leaf_rts) == -2 &&
                      !memcmp(&cpu, &before, sizeof cpu) && g_recomp_stack_top == 1 &&
                      g_cpu_entry_s[1] == 0x777 && !g_cpu_entry_hrv[1] && !ram[0x40] &&
                      !g_sr_current_guest_block, "declined leaf restores borrowed slot");
                cpu.X = 0x50;
                cpu.x_flag = 1;
                check(sr_script_leaf_rts(&cpu, 0x8150, leaf_ready, leaf_rts) == -2,
                      "leaf requires the exact wide entry");
                cpu.x_flag = 0;
                cpu.host_return_valid = 0;
                check(sr_script_leaf_rts(&cpu, 0x8150, leaf_ready, leaf_rts) == -2,
                      "leaf cannot consume an unpaired return");
                cpu.host_return_valid = 1;
                cpu.PB = 1;
                check(sr_script_leaf_rts(&cpu, 0x8150, leaf_ready, leaf_rts) == -2,
                      "leaf cannot change program bank");
                cpu.PB = 0;
                cpu.D = 0x100;
                check(sr_script_leaf_rts(&cpu, 0x8150, leaf_ready, leaf_rts) == -2,
                      "leaf requires direct page zero");
                cpu.D = 0;
                cpu._flag_D = 1;
                check(sr_script_leaf_rts(&cpu, 0x8150, leaf_ready, leaf_rts) == -2,
                      "leaf requires binary arithmetic");
                cpu._flag_D = 0;
                cpu.ram = NULL;
                check(sr_script_leaf_rts(&cpu, 0x8150, leaf_ready, leaf_rts) == -2,
                      "leaf requires bound WRAM");
                cpu.ram = ram;
#if defined(__unix__) || defined(__APPLE__)
                if (nested) leaf_violation_tests(&cpu);
#endif
                check(sr_script_leaf_rts(&cpu, 0x8150, leaf_ready, leaf_rts) == -1 &&
                      !memcmp(&cpu, &reference, sizeof cpu) && g_cpu_entry_s[1] == 0x777 &&
                      !g_cpu_entry_hrv[1], "root and nested leaves match full wrapper");
            }
            check(cpu.S == (nested ? 0x1fb : 0x1ff) && cpu.A == 0xb521 && cpu._flag_N &&
                  ram[0x40] == 1 && g_sr_current_guest_block == 0x8155 &&
                  ram[0x1fe] == 2 && ram[0x1ff] == 0x81 &&
                  (!nested || (ram[0x1fc] == 0x12 && ram[0x1fd] == 0xab &&
                               ram[0x1fa] == 0x12 && ram[0x1fb] == 0x83)) &&
                  g_cpu_return_scope == &outer && g_recomp_stack_top == 1 &&
                  !g_sr_paired_tail_driver && !g_sr_paired_tail_owner && !g_tailcall_context_valid,
                  "leaf consumes one RTS and leaves parent state intact");
            cpu_return_scope_end(&outer);
            RecompStackPop();
        }
    }
}

static void script_tests(void) {
    leaf_tests();
    nested_script_tests(false);
    nested_script_tests(true);
    script_adoption(false);
    script_adoption(true);
    script_repeat();
    for (int i = SCRIPT_CHAIN; i <= SCRIPT_CHAIN_FRAME; ++i)
        script_chain((enum ScriptCase)i);
    for (int i = SCRIPT_NORMAL; i <= SCRIPT_MIRRORED; ++i)
        script_paths((enum ScriptCase)i);
    CpuState cpu = {0};
    cpu.ram = ram;
    cpu.S = 32;
    RecompStackPush(NULL);
    check(sr_script_available(&cpu, 2) && !sr_script_available(&cpu, ~0u),
          "bounded manual stack and depth");
    cpu.S = 31;
    check(!sr_script_available(&cpu, 1), "no wrapping manual pushes");
    cpu.S = 0x1fd;
    PairedTailDriver owner = {NULL, &cpu, cpu.S, 1, g_recomp_stack_top - 1};
    g_sr_paired_tail_driver = &owner;
    check(sr_script_available(&cpu, 3), "ordinary active HLE caller admits scripts");
    g_sr_paired_tail_owner = &owner;
    check(!sr_script_available(&cpu, 3), "active adoption cannot start another script");
    g_sr_paired_tail_owner = g_sr_paired_tail_driver = NULL;
#if !SNESRECOMP_MINIMAL_ENTRY_DIAGNOSTICS
    g_sr_mx_history_enabled = 1;
    check(!sr_script_available(&cpu, 3), "active entry history requires ordinary execution");
    g_sr_mx_history_enabled = 0;
#endif
    cpu.D = 1;
    check(!sr_script_available(&cpu, 1), "requires direct page zero");
    cpu.D = 0;
    cpu._flag_D = 1;
    check(!sr_script_available(&cpu, 1), "requires binary arithmetic");
    cpu._flag_D = 0;
    cpu.m_flag = 1;
    check(!sr_script_available(&cpu, 1), "requires wide accumulator");
    cpu.m_flag = 0;
    cpu.x_flag = 1;
    check(!sr_script_available(&cpu, 1), "requires wide indices");
    cpu.x_flag = 0;
    g_sr_runner_event_mask = SR_EVENT_MASK_MEMORY_WRITE;
    check(!sr_script_available(&cpu, 1), "observed stores use normal code");
    g_sr_runner_event_mask = 0;
    check(sr_script_hle(&cpu, 0x8130, 0x8100, 0x210, script_ready, script_body) == -2,
          "requires an existing paired child frame");
    RecompStackPop();
}
