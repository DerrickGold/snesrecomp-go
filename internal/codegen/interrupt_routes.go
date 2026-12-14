package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Keep the optimization frontier bounded. A vector and its direct body
// can nominate a child. Only the next immutable emission consumes the list.
// This never creates a body, removes a fallback or infers a dynamic target.
func (c *CompactCatalog) DiscoverInterruptTargets(plan ir.InterruptRoutes) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.interruptTargets == nil {
		c.interruptTargets = make(map[uint32]bool)
	}
	for _, target := range plan.Direct {
		c.interruptTargets[target] = true
	}
	for _, target := range plan.Handlers {
		c.interruptTargets[target] = true
	}
}

// InterruptTargets is read only after all discovery workers have stopped.
func (c *CompactCatalog) InterruptTargets() map[uint32]bool { return c.interruptTargets }

// Bind only exact public rows. The runtime checks the PC again because
// overlay packagers can rewrite the final registry. The portable entry
// also accepts any other vector using the normal lookup.
func (c *CompactCatalog) writeInterruptVectors(h, out *strings.Builder, registry []DispatchRow) {
	h.WriteString("#define SNESRECOMP_INTERRUPT_ROUTES 1\nRecompReturn sr_compact_interrupt_from(CpuState *, uint32, uint16, uint32);\n")
	out.WriteString(`
RecompReturn sr_compact_interrupt_from(CpuState *cpu, uint32 vector, uint16 stack, uint32 source) {
    switch (vector) {
`)
	seen := map[uint32]bool{}
	for i, row := range registry {
		if c.InterruptRoots[row.Address] != ir.HardwareVector || seen[row.Address] {
			continue
		}
		seen[row.Address] = true
		c.NoteSemantic("IRQ_VECTOR", row.Address)
		fmt.Fprintf(out, "    case 0x%06xu: return sr_dispatch_vector_row(cpu, vector, stack, source, %du);\n", row.Address, i)
	}
	out.WriteString(`    default: return cpu_dispatch_pc_from(cpu, vector, stack, source);
    }
}
`)
}

// A compact route may point into the public registry or borrow a slot
// vector. Only the representation differs. Both forms select live M/X.
func (c *CompactCatalog) irqFields() (string, string) {
	if c.DirectRoutes {
		return "pc24", "variant"
	}
	return "address", "slots"
}

func (c *CompactCatalog) writeInterruptCalls(h, out *strings.Builder, used map[string]bool) {
	active := false
	for name := range c.callSites {
		if used == nil || used[name] {
			active = true
			break
		}
	}
	if !active {
		return
	}
	pc, slots := c.irqFields()
	for _, kind := range []string{"JSR", "JSL"} {
		if len(c.semanticSites["IRQ_"+kind]) == 0 {
			continue
		}
		name := "sr_compact_irq_" + strings.ToLower(kind)
		fmt.Fprintf(h, "int %s(CpuState *, uint16, const SrCompactCallSite *);\n", name)
		bytes, bank, change, restore, leave, stat := 2, "", "", "", "sr_call_leave(cpu, &scope, result, top)", "SR_STAT_CALL"
		if kind == "JSL" {
			bytes = 3
			bank = "low[2] = pb;"
			change = "cpu->PB = (uint8)(site->route->" + pc + " >> 16);"
			restore = "cpu->PB = pb;"
			leave = "sr_call_leave_long(cpu, &scope, result, top, pb)"
			stat = "SR_STAT_CALL_LONG"
		}
		// Keep the same return owner even when the callee unwinds, parks or
		// changes its cleanup. The original leave helper owns all uncommon exits.
		fmt.Fprintf(out, `
NOINLINE int %s(CpuState *cpu, uint16 entry, const SrCompactCallSite *site) {
    const unsigned bytes = %du, top = cpu->S;
    if (top < bytes || top >= 0x2000u || !sr_interrupt_stack_ready(cpu) || g_sr_call_mx_check_enabled)
        return sr_compact_call(cpu, entry, NULL, site);
    const unsigned mx = ((cpu->m_flag & 1u) << 1) | (cpu->x_flag & 1u);
    const SrCompactCallee fn = site->route->%s[mx];
    if (!fn) return sr_compact_call(cpu, entry, NULL, site);
    const uint8 pb = cpu->PB;
    const uint16 ret = (uint16)(site->pc_flags + bytes);
    uint8 *low = cpu->ram + (top + 1u - bytes);
    CpuReturnScope scope;
    SR_CALL_STAT(%s);
    %s
    low[1] = (uint8)(ret >> 8);
    low[0] = (uint8)ret;
    cpu->S = (uint16)(top - bytes);
    cpu->host_return_valid = 1;
    cpu_return_scope_begin(&scope, cpu, ((uint32)pb << 16) | (uint16)(ret + 1u), entry, bytes);
    %s
    const RecompReturn result = fn(cpu);
    if (result != RECOMP_RETURN_NORMAL) return %s;
    SR_CALL_STAT(SR_STAT_LEAVE_NORMAL);
    %s
    cpu_return_scope_end(&scope);
    if (!scope.adjusted_return) cpu->S = (uint16)top;
    return -1;
}
`, name, bytes, slots, stat, bank, change, leave, restore)
	}
}

// Specialize only a plain JSR (abs,X) with a closed, two-byte table.
// The indexed JSR convention pushes a physical return word and does not
// open a direct-call owner. Preserve that distinction for nested calls.
func (c *CompactCatalog) writeInterruptPhase(h, out *strings.Builder) {
	if len(c.semanticSites["IRQ_PHASE"]) == 0 {
		return
	}
	pc, slots := c.irqFields()
	h.WriteString("int sr_compact_irq_phase(CpuState *, const SrCompactDispatchSite *);\n")
	fmt.Fprintf(out, `
NOINLINE int sr_compact_irq_phase(CpuState *cpu, const SrCompactDispatchSite *site) {
#if SNESRECOMP_SEMANTIC_DISPATCH_TRACE
    return sr_compact_dispatch_indexed(cpu, site, 0u);
#else
    const unsigned top = cpu->S;
    const unsigned index = cpu->X >> 1;
    if (index >= site->count || top < 2u || top >= 0x2000u || !sr_interrupt_stack_ready(cpu))
        return sr_compact_dispatch_indexed(cpu, site, 0u);
    const SrCompactRoute *route = site->routes[index];
    const unsigned mx = ((cpu->m_flag & 1u) << 1) | (cpu->x_flag & 1u);
    const SrCompactCallee fn = route ? route->%s[mx] : NULL;
    if (!fn) return sr_compact_dispatch_indexed(cpu, site, 0u);
    const uint16 ret = (uint16)(site->source_pc + 2u);
    const uint8 pb = cpu->PB;
    cpu->ram[top] = (uint8)(ret >> 8);
    cpu->ram[top-1u] = (uint8)ret;
    cpu->S = (uint16)(top - 2u);
    cpu->host_return_valid = 1;
    cpu->PB = (uint8)(route->%s >> 16);
    const RecompReturn result = fn(cpu);
    if (result == RECOMP_RETURN_PARKED_WAIT || result == RECOMP_RETURN_OWNED_UNWIND)
        return result;
    cpu->PB = pb;
    if (result == RECOMP_RETURN_NORMAL) return -1;
    cpu_trace_event(cpu, 0, CPU_TR_NLR_PROPAGATE, (uint8)result, 0);
    cpu_trace_mark_nlr_exit(BD_EXIT_KIND_SKIP_PROPAGATION);
    return result == RECOMP_RETURN_TAILCALL ? result : (int)result - 1;
#endif
}
`, slots, pc)
}
