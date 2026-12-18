package codegen

import (
	"fmt"
	"sort"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// DispatchRow describes the published slots at one guest entry point.
type DispatchRow struct {
	Address uint32
	Name    string
	Slots   [4]string
}

// SparseSlots returns callable names in the live M/X order used by
// sr_dispatch_variant. Aliases keep one position per occupied width.
func SparseSlots(slots [4]string) (mask uint8, names []string) {
	for i, name := range slots {
		if name != "" {
			mask |= 1 << i
			names = append(names, name)
		}
	}
	return
}

type compactRoute struct {
	address uint32
	slots   [4]string
	missing [4]string
}

type compactCallSite struct {
	route  string
	packed uint32
}

func (context *Context) compactCallRoute(address uint32, baseName string) string {
	return context.callRoute(context.Compact, address, baseName)
}

// callRoute records the bodies of a routine at all four widths.
func (context *Context) callRoute(catalog *CompactCatalog, address uint32, baseName string) string {
	route := compactRoute{address: address}
	survivors := context.variantsAt(address)
	for i, pair := range allVariants {
		target, ok := context.variantDispatchTarget(address, survivors, pair)
		if ok {
			route.slots[i] = fmt.Sprintf("%s_M%dX%d", baseName, target[0], target[1])
		} else if !context.StripEntryNames {
			route.missing[i] = fmt.Sprintf("%s_M%dX%d", baseName, pair[0], pair[1])
		}
	}
	name := compactSymbol("route", fmt.Sprint(route))
	catalog.mu.Lock()
	catalog.routes[name] = route
	catalog.mu.Unlock()
	return name
}

func (context *Context) compactCall(op ir.Call, address uint32, baseName string) []string {
	name := context.compactCallRoute(address, baseName)
	packed := *op.SourcePC&0xffffff | uint32(op.EntryM&1)<<24 | uint32(op.EntryX&1)<<25
	caller := fmt.Sprintf("%q", context.CurrentName)
	if context.StripEntryNames {
		caller = "NULL"
		// Only the low guest PC word contributes to the hardware return
		// address. The bank and expected M/X are used by the diagnostic.
		packed = *op.SourcePC & 0xffff
	}
	if op.Long {
		packed |= 1 << 26
	}
	if context.StripEntryNames {
		var fast string
		if s := context.leafAt(op, address); s != nil {
			context.Compact.NoteSemantic("CALL_CANDIDATE", *op.SourcePC)
			if context.Compact.Semantic.Calls && context.Compact.Semantic.Profit && !s.Cost().Worthwhile() {
				context.Compact.NoteSemantic("STATE_CALL_REJECT", *op.SourcePC)
			} else if context.Compact.Semantic.Calls {
				fast = context.Compact.leafHelper(s)
				if fast != "" {
					context.Compact.NoteSemantic("CALL", *op.SourcePC)
					if context.Compact.Semantic.Proofs {
						if s.Memory.FullBank {
							context.Compact.NoteSemantic("PROOF_BANK", *op.SourcePC)
						}
						if s.UsesRMW() {
							context.Compact.NoteSemantic("PROOF_RMW", *op.SourcePC)
						}
					}
					if s.Graph != nil {
						kind := "GRAPH_CALL"
						if s.Graph.RegisterStack {
							context.Compact.NoteSemantic("PROOF_STACK", *op.SourcePC)
						}
						if s.Graph.CopyGuard {
							context.Compact.NoteSemantic("PROOF_COPY", *op.SourcePC)
						}
						if s.Graph.Status {
							context.Compact.NoteSemantic("PROOF_STATUS", *op.SourcePC)
						}
						for _, n := range s.Graph.Nodes {
							if n.Repeat > 0 {
								context.Compact.NoteSemantic("PROOF_REPEAT", *op.SourcePC)
								break
							}
						}
						if s.Graph.Calls > 0 {
							context.Compact.NoteSemantic("NESTED", *op.SourcePC)
						}
						if s.Graph.Partial {
							kind = "PARTIAL_CALL"
						}
						context.Compact.NoteSemantic(kind, *op.SourcePC)
					}
					if context.Compact.Semantic.Forward && len(ir.ForwardChecked(s.Body)) < len(s.Body) {
						context.Compact.NoteSemantic("FORWARD_CALL", *op.SourcePC)
					}
				}
			}
		}
		site := compactCallSite{name, packed}
		symbol := compactSymbol("callsite", fmt.Sprintf("%s:%08x", site.route, site.packed))
		context.Compact.mu.Lock()
		context.Compact.callSites[symbol] = site
		context.Compact.mu.Unlock()
		call := fmt.Sprintf("sr_compact_call(cpu, _entry_s, NULL, &%s)", symbol)
		if fast != "" {
			call = fmt.Sprintf("%s(cpu, _entry_s, &%s)", fast, symbol)
		} else if target, ok := context.InterruptRoutes.Direct[*op.SourcePC]; ok && target == address {
			kind := "jsr"
			if op.Long {
				kind = "jsl"
			}
			context.Compact.NoteSemantic("IRQ_"+strings.ToUpper(kind), *op.SourcePC)
			call = fmt.Sprintf("sr_compact_irq_%s(cpu, _entry_s, &%s)", kind, symbol)
		}
		exit := "  if (_k >= 0) { RecompStackPop(); return (RecompReturn)_k; }"
		if context.Compact.Semantic.ShareCallExits && context.Compact.DirectRoutes {
			exit = "  if (_k >= 0) return sr_compact_propagate(_k);"
		}
		return []string{
			"{ int _k = " + call + ";",
			exit,
			"}",
		}
	}
	return []string{
		fmt.Sprintf("{ static const SrCompactCallSite _site = {&%s, 0x%08xu};", name, packed),
		fmt.Sprintf("  int _k = sr_compact_call(cpu, _entry_s, %s, &_site);", caller),
		"  if (_k >= 0) { RecompStackPop(); return (RecompReturn)_k; }",
		"}",
	}
}

func (catalog *CompactCatalog) markCompactCallSiteRoutes(used map[string]bool) {
	if used == nil {
		return
	}
	for name, site := range catalog.callSites {
		if used[name] {
			used[site.route] = true
		}
	}
}

func (catalog *CompactCatalog) writeCompactCallSites(h, c *strings.Builder, used map[string]bool) {
	names := make([]string, 0, len(catalog.callSites))
	for name := range catalog.callSites {
		if used == nil || used[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		site := catalog.callSites[name]
		fmt.Fprintf(h, "extern const SrCompactCallSite %s;\n", name)
		fmt.Fprintf(c, "const SrCompactCallSite %s = {&%s, 0x%08xu};\n", name, site.route, site.packed)
	}
}

func (catalog *CompactCatalog) writeCompactRoutes(h, c *strings.Builder, used map[string]bool, registry []DispatchRow) {
	routes := make(map[string]compactRoute)
	for name, route := range catalog.routes {
		if used == nil || used[name] {
			routes[name] = route
		}
	}
	if len(routes) == 0 {
		return
	}
	// An alias can share the four callees but have a different bank.
	// Borrow the entire row only when its PC is also identical.
	direct := make(map[compactRoute]int)
	registryIndex := make(map[[4]string]int, len(registry))
	for i, row := range registry {
		if catalog.DirectRoutes {
			key := compactRoute{address: row.Address, slots: row.Slots}
			if _, found := direct[key]; !found {
				direct[key] = i
			}
		}
		if _, exists := registryIndex[row.Slots]; !exists {
			registryIndex[row.Slots] = i
		}
	}
	// The runtime owns the route and site layouts and the call itself, so the
	// whole direct call is one function there. The compact names stay as the
	// generated code's spelling.
	if catalog.DirectRoutes {
		if catalog.Semantic.ShareCallExits {
			// The callee has finished before this cold path is entered. Avoid
			// retaining an additional host frame on ordinary recursive calls.
			h.WriteString("RecompReturn sr_compact_propagate(int result);\n")
			c.WriteString("\nNOINLINE RecompReturn sr_compact_propagate(int result) {\n    RecompStackPop();\n    return (RecompReturn)result;\n}\n")
		}
		h.WriteString(`
#define SNESRECOMP_COMPACT_DIRECT_ROUTES 1
typedef SrCallee SrCompactCallee;
typedef DispatchEntry SrCompactRoute;
typedef SrRowCallSite SrCompactCallSite;
#define sr_compact_call(cpu, entry_s, caller, site) sr_call_row((cpu), (entry_s), (caller), (site))
`)
	} else {
		h.WriteString(`
typedef SrCallee SrCompactCallee;
typedef SrCallRoute SrCompactRoute;
typedef SrCallSite SrCompactCallSite;
#define sr_compact_call(cpu, entry_s, caller, site) sr_call_site((cpu), (entry_s), (caller), (site))
`)
	}
	names, callees := make([]string, 0, len(routes)), map[string]bool{}
	for name, route := range routes {
		names = append(names, name)
		for _, callee := range route.slots {
			if callee != "" {
				callees[callee] = true
			}
		}
	}
	sort.Strings(names)
	calleeNames := make([]string, 0, len(callees))
	for name := range callees {
		calleeNames = append(calleeNames, name)
	}
	sort.Strings(calleeNames)
	for _, name := range calleeNames {
		fmt.Fprintf(c, "RecompReturn %s(CpuState *cpu);\n", name)
	}
	for _, name := range names {
		route := routes[name]
		if index, ok := direct[route]; ok {
			fmt.Fprintf(h, "#define %s (g_dispatch_table[%d])\n", name, index)
			continue
		}
		fmt.Fprintf(h, "extern const SrCompactRoute %s;\n", name)
		missingName := "NULL"
		var slots, missing [4]string
		for i, target := range route.slots {
			slots[i], missing[i] = "NULL", "NULL"
			if target != "" {
				slots[i] = target
			} else if route.missing[i] != "" {
				missingName = name + "_missing"
				missing[i] = fmt.Sprintf("%q", route.missing[i])
			}
		}
		if missingName != "NULL" {
			fmt.Fprintf(c, "static const char *const %s[4] = {%s};\n", missingName, strings.Join(missing[:], ", "))
		}
		vector := "{" + strings.Join(slots[:], ", ") + "}"
		if catalog.DirectRoutes && catalog.SparseDispatch {
			mask, names := SparseSlots(route.slots)
			pointer := "NULL"
			if len(names) > 0 {
				pointer = name + "_slots"
				fmt.Fprintf(c, "static const SrCompactCallee %s[] = {%s};\n", pointer, strings.Join(names, ", "))
			}
			fmt.Fprintf(c, "const SrCompactRoute %s = {0x%06xu, 0x%xu, %s};\n", name, route.address, mask, pointer)
			continue
		}
		if catalog.DirectRoutes {
			// Some destinations have no public row. Keep all slots locally,
			// including NULL for every missing M/X combination.
			fmt.Fprintf(c, "const SrCompactRoute %s = {0x%06xu, %s};\n", name, route.address, vector)
			continue
		}
		if index, found := registryIndex[route.slots]; found && !catalog.SparseDispatch {
			vector = fmt.Sprintf("g_dispatch_table[%d].variant", index)
		} else {
			fmt.Fprintf(c, "static const SrCompactCallee %s_slots[4] = %s;\n", name, vector)
			vector = name + "_slots"
		}
		fmt.Fprintf(c, "const SrCompactRoute %s = {0x%06xu, %s, %s};\n", name, route.address, vector, missingName)
	}
}
