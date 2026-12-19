package codegen

import (
	"fmt"
	"sort"
	"strings"
)

type CompactDispatchFrame uint8

const (
	CompactDispatchTail CompactDispatchFrame = iota
	CompactDispatchJSR
	CompactDispatchPushed8
	CompactDispatchPushed16
)

// CompactDispatchSite is the decoded convention at an indexed transfer. It
// preserves the order of frame preparation, index computation, and tracing.
type CompactDispatchSite struct {
	SourcePC, TracePC uint32
	Divisor           uint8
	UseY              bool
	Long              bool // a bank byte is present even in parallel tables
	Frame             CompactDispatchFrame
}

type compactDispatch struct {
	site   CompactDispatchSite
	routes []string
}

// CompactDispatchTable records the resolved destinations of a closed indexed
// transfer. Empty entries remain empty. The caller owns the continuation
// and the handling of returns that must leave its activation.
func (context *Context) CompactDispatchTable(site CompactDispatchSite, addresses []uint32, targets []string) string {
	return context.dispatchTable(context.Compact, site, addresses, targets)
}

// PromotedDispatchTable does the same for a promoted body.
func (context *Context) PromotedDispatchTable(site CompactDispatchSite, addresses []uint32, targets []string) string {
	return context.dispatchTable(context.Promoted, site, addresses, targets)
}

func (context *Context) dispatchTable(catalog *CompactCatalog, site CompactDispatchSite, addresses []uint32, targets []string) string {
	routes := make([]string, len(addresses))
	hasTarget := false
	for i, address := range addresses {
		if address != 0 {
			routes[i] = context.callRoute(catalog, address&0xffffff, targets[i])
			hasTarget = true
		}
	}
	if !hasTarget {
		return ""
	}
	name := compactSymbol("dispatch", fmt.Sprintf("%v:%s", site, strings.Join(routes, ",")))
	catalog.mu.Lock()
	catalog.dispatches[name] = compactDispatch{site: site, routes: routes}
	catalog.mu.Unlock()
	return name
}

func (catalog *CompactCatalog) markCompactDispatchRoutes(used map[string]bool) {
	if used == nil {
		return
	}
	for name, table := range catalog.dispatches {
		if used[name] {
			for _, route := range table.routes {
				if route != "" {
					used[route] = true
				}
			}
		}
	}
}

func (catalog *CompactCatalog) writeCompactDispatches(h, c *strings.Builder, used map[string]bool) {
	var names []string
	for name := range catalog.dispatches {
		if used == nil || used[name] {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return
	}
	sort.Strings(names)
	h.WriteString(`
typedef struct SrCompactDispatchSite {
    const SrCompactRoute *const *routes;
    uint32 source_pc;
    uint32 trace_pc;
    uint16 count;
    uint8 divisor;
    uint8 mode;
} SrCompactDispatchSite;
int sr_compact_dispatch_indexed(CpuState *cpu, const SrCompactDispatchSite *site);
`)
	jumps := false
	for _, name := range names {
		jumps = jumps || catalog.dispatches[name].site.Frame == CompactDispatchTail
	}
	if jumps {
		h.WriteString("RecompReturn sr_compact_dispatch_tail(CpuState *cpu, const SrCompactDispatchSite *site, uint32 entry_context);\n")
	}
	if catalog.Semantic.InterruptPhases {
		catalog.writeInterruptPhase(h, c)
	}
	address, slots, missing := "route->address", "route->slots[mx]", "route->missing ? route->missing[mx] : NULL"
	if catalog.DirectRoutes {
		address, slots, missing = "route->pc24", "route->variant[mx]", "NULL"
		if catalog.SparseDispatch {
			slots = "sr_dispatch_variant(route, mx)"
		}
	}
	fmt.Fprintf(c, `
enum {
    SR_DISPATCH_TAIL,
    SR_DISPATCH_JSR,
    SR_DISPATCH_PUSHED_8,
    SR_DISPATCH_PUSHED_16,
    SR_DISPATCH_Y = 4,
    SR_DISPATCH_LONG = 8
};

static uint16 sr_dispatch_index(const CpuState *cpu, const SrCompactDispatchSite *site) {
    const uint16 index = (site->mode & SR_DISPATCH_Y) ? cpu->Y : cpu->X;
    return site->divisor == 2 ? index >> 1 : site->divisor == 3 ? index / 3u : index;
}

// Select the bank of a routed target and leave a trace of both.
static void sr_dispatch_bank(CpuState *cpu, const SrCompactDispatchSite *site, uint32 address) {
#if SNESRECOMP_SEMANTIC_DISPATCH_TRACE
    cpu_trace_resolved_dispatch(cpu, address, site->trace_pc);
#endif
    const uint8 target_bank = (site->mode & SR_DISPATCH_LONG) ? (uint8)(address >> 16) : cpu_near_bank(cpu, (uint8)(address >> 16));
    cpu_trace_pb_change(cpu, 0, cpu->PB, target_bank, CPU_TR_JSL);
    cpu->PB = target_bank;
}

// A negative result continues along the caller's fall-through. The caller
// retains its own continuation label and handles activation unwinding.
NOINLINE int sr_compact_dispatch_indexed(CpuState *cpu, const SrCompactDispatchSite *site) {
    const uint8 frame = site->mode & 3u;
    if (frame == SR_DISPATCH_JSR) {
        const uint16 ret = (uint16)(site->source_pc + 2u);
        cpu_write8(cpu, 0, cpu->S, (uint8)(ret >> 8));
        cpu->S = (uint16)(cpu->S - 1);
        cpu_write8(cpu, 0, cpu->S, (uint8)ret);
        cpu->S = (uint16)(cpu->S - 1);
    }
    cpu->host_return_valid = 1;
    const uint16 index = sr_dispatch_index(cpu, site);
    if (index >= site->count) {
        (void)cpu_trace_dispatch_oob(cpu, site->source_pc, index);
        if (frame >= SR_DISPATCH_PUSHED_8)
            cpu->S = (uint16)(cpu->S + frame - SR_DISPATCH_PUSHED_8 + 1u);
        return -1;
    }
    const SrCompactRoute *route = site->routes[index];
    if (!route) return -1;
    const uint32 address = %s;
    const uint8 saved_pb = cpu->PB;
    sr_dispatch_bank(cpu, site, address);
    const unsigned mx = ((cpu->m_flag & 1u) << 1) | (cpu->x_flag & 1u);
    const SrCompactCallee callee = %s;
    const RecompReturn result = callee ? callee(cpu)
        : sr_missing_mx_variant_warn(cpu, address, mx >> 1, mx & 1u, %s);
    if (result == RECOMP_RETURN_PARKED_WAIT || result == RECOMP_RETURN_OWNED_UNWIND)
        return result;
    cpu_trace_pb_change(cpu, 0, cpu->PB, saved_pb, CPU_TR_RTL);
    cpu->PB = saved_pb;
    if (result == RECOMP_RETURN_NORMAL) return -1;
    cpu_trace_event(cpu, 0, CPU_TR_NLR_PROPAGATE, (uint8)result, 0);
    cpu_trace_mark_nlr_exit(BD_EXIT_KIND_SKIP_PROPAGATION);
    return result == RECOMP_RETURN_TAILCALL ? result : (int)result - 1;
}
`, address, slots, missing)
	if jumps {
		fmt.Fprintf(c, `
// A jump through a table has no return frame. The target takes over the
// jumping activation, which is retired on every path out of here.
NOINLINE RecompReturn sr_compact_dispatch_tail(CpuState *cpu, const SrCompactDispatchSite *site, uint32 entry_context) {
    RecompReturn result = RECOMP_RETURN_NORMAL;
    cpu->host_return_valid = (uint8)(entry_context >> 16);
    const uint16 index = sr_dispatch_index(cpu, site);
    const SrCompactRoute *route = index < site->count ? site->routes[index] : NULL;
    if (route) {
        const uint32 address = %s;
        sr_dispatch_bank(cpu, site, address);
        const unsigned mx = ((cpu->m_flag & 1u) << 1) | (cpu->x_flag & 1u);
        const SrCompactCallee callee = %s;
        if (callee) return sr_tail_transfer_to(cpu, entry_context, address, callee);
        result = sr_missing_mx_variant_warn(cpu, address, mx >> 1, mx & 1u, %s);
    } else if (index >= site->count) {
        result = cpu_trace_dispatch_oob(cpu, site->source_pc, index);
    }
    RecompStackPop();
    return result;
}
`, address, slots, missing)
	}
	for _, name := range names {
		table := catalog.dispatches[name]
		fmt.Fprintf(h, "extern const SrCompactDispatchSite %s;\n", name)
		fmt.Fprintf(c, "static const SrCompactRoute *const %s_routes[] = {\n", name)
		for _, route := range table.routes {
			reference := "NULL"
			if route != "" {
				reference = "&" + route
			}
			fmt.Fprintf(c, "    %s,\n", reference)
		}
		mode := [...]string{"SR_DISPATCH_TAIL", "SR_DISPATCH_JSR", "SR_DISPATCH_PUSHED_8", "SR_DISPATCH_PUSHED_16"}[table.site.Frame]
		if table.site.Long {
			mode += " | SR_DISPATCH_LONG"
		}
		if table.site.UseY {
			mode += " | SR_DISPATCH_Y"
		}
		fmt.Fprintf(c, "};\nconst SrCompactDispatchSite %s = {%s_routes, 0x%06xu, 0x%06xu, %du, %du, %s};\n",
			name, name, table.site.SourcePC, table.site.TracePC, len(table.routes), table.site.Divisor, mode)
	}
}
