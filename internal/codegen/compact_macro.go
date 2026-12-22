package codegen

import (
	"fmt"
	pricing "github.com/DerrickGold/snesrecomp-go/internal/ir/cost"
	"sort"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func parameterName(parameter ir.Parameter) string {
	return fmt.Sprintf("_operand%d", parameter.Slot)
}

func parameterType(parameter ir.Parameter) string {
	if parameter.Width == 4 {
		return "uint32"
	}
	return ctype(parameter.Width)
}

// CompactMacro shares a typed sequence in one native call. Use at most three
// arguments beyond CpuState, so the caller can keep them in ARM registers.
func (context *Context) CompactMacro(ops []ir.Op) (string, bool) {
	if context.Compact == nil {
		return "", false
	}
	bind := ir.BindTemplate
	if context.Compact.Semantic.Proofs {
		bind = ir.BindProofTemplate
	}
	template, ok := bind(ops)
	if !ok || len(template.Bindings) > 3 {
		return "", false
	}
	return context.emitTemplate(template, 0)
}

// CompactRegion is separate from fixed three-instruction macros. Their
// identities and selection thresholds stay stable when this option is off.
func (context *Context) CompactRegion(template ir.Template, length int) (string, bool) {
	if context.Compact == nil || context.Compact.NativeRegions <= 0 || len(template.Bindings) > 3 || length < 4 || length > 12 {
		return "", false
	}
	return context.emitTemplate(template, length)
}

func (context *Context) emitTemplate(template ir.Template, length int) (string, bool) {
	return context.emitSharedTemplate(template, length, templateCost{})
}

type templateCost struct{ length, body, args int }

// SemanticMacro uses the existing native call ABI. Do not run region
// state collapse here: every original bus observation must be retained.
func (context *Context) SemanticMacro(t ir.Template, n, weight int) (string, bool) {
	if context.Compact == nil || !context.Compact.Semantic.SemanticCompact || n < 2 || n > ir.CompactWindow || len(t.Bindings) > 3 {
		return "", false
	}
	return context.emitSharedTemplate(t, 0, templateCost{n, len(t.Ops) + weight, len(t.Bindings)})
}

func (context *Context) emitSharedTemplate(template ir.Template, length int, cost templateCost) (string, bool) {
	params, args := []string{"CpuState *cpu"}, []string{"cpu"}
	for _, binding := range template.Bindings {
		params = append(params, parameterType(binding.Parameter)+" "+parameterName(binding.Parameter))
		args = append(args, context.Compact.literalArgument(fmt.Sprintf("0x%xu", binding.Value)))
	}
	key := ir.OperationKey(template.Ops)
	if length != 0 {
		key = fmt.Sprintf("region:%d\n%s", length, key)
	}
	if cost.length > 0 {
		key = fmt.Sprintf("shared:%d\n%s", cost.length, key)
	}
	name := compactSymbol("macro", key)
	// The identity comes from typed operations and parameter slots. The
	// canonical body is independent of which worker encounters it.
	catalog := context.Compact
	catalog.mu.Lock()
	if catalog.macroSites[name] == nil {
		catalog.macroSites[name] = make(map[uint32]struct{})
	}
	catalog.macroSites[name][context.CurrentSite&0xffffff] = struct{}{}
	if length != 0 {
		if catalog.regionLength == nil {
			catalog.regionLength = make(map[string]int)
		}
		catalog.regionLength[name] = length
	}
	if cost.length > 0 {
		if catalog.compactCosts == nil {
			catalog.compactCosts = map[string]templateCost{}
		}
		catalog.compactCosts[name] = cost
	}
	_, exists := catalog.helpers[name]
	allowed := catalog.macroSelection != nil && catalog.macroSelection[name]
	catalog.mu.Unlock()
	if !allowed {
		return "", false
	}
	if !exists {
		var body []string
		if length != 0 {
			var saved ir.RegionSavings
			collapse := ir.CollapseRegionState
			if context.ComposeCompactIR {
				collapse = ir.CollapseComposedRegionState
			}
			template.Ops, saved = collapse(template.Ops)
			body = append(body, fmt.Sprintf("/* native region length=%d reads=%d writes=%d nz=%d */", length, saved.Reads, saved.Writes, saved.NZ))
		}
		for i := 0; i < len(template.Ops); i++ {
			if catalog.ShareNZ {
				if call, n := compactNZ(template.Ops[i:]); n != 0 {
					body = append(body, call)
					i += n - 1
					continue
				}
			}
			lines, err := EmitOperation(&Context{}, template.Ops[i])
			if err != nil {
				return "", false
			}
			if _, ok := template.Ops[i].(ir.ShiftRun); ok && (length != 0 || context.ComposeCompactIR) {
				body = append(body, "{")
				body = append(body, lines...)
				body = append(body, "}")
			} else {
				body = append(body, lines...)
			}
		}
		declaration := fmt.Sprintf("void %s(%s)", name, strings.Join(params, ", "))
		catalog.mu.Lock()
		catalog.helpers[name] = compactDefinition{declaration: declaration, body: strings.Join(body, "\n")}
		catalog.mu.Unlock()
	}
	return fmt.Sprintf("%s(%s);", name, strings.Join(args, ", ")), true
}

// SetMacroSelection installs the set from the first emission pass, before
// parallel workers start. A nil set collects potential sites with native
// inline or per-instruction emission.
func (catalog *CompactCatalog) SetMacroSelection(selection map[string]bool) {
	catalog.macroSelection = selection
}

// RepeatedMacros selects templates used at several independent guest PCs.
// M/X variants and overlapping entry graphs can duplicate one physical site.
func (catalog *CompactCatalog) RepeatedMacros() map[string]bool {
	selected := make(map[string]bool)
	type candidate struct {
		name  string
		score int
	}
	var regions, templates []candidate
	for name, sites := range catalog.macroSites {
		if t, ok := catalog.compactCosts[name]; ok {
			// Estimate saved calls less argument materialization and the
			// single out-of-line body. Count distinct guest PCs only.
			score := pricing.Shared(len(sites), 2*(t.length-1)+1, t.args, t.body+4)
			if len(sites) >= 6 && score > 0 {
				templates = append(templates, candidate{name, score})
			}
		} else if n := catalog.regionLength[name]; n > 0 {
			if len(sites) >= 4 {
				regions = append(regions, candidate{name, (n - 1) * len(sites)})
			}
		} else if len(sites) >= 3 {
			selected[name] = true
		}
	}
	sort.Slice(templates, func(i, j int) bool {
		if templates[i].score != templates[j].score {
			return templates[i].score > templates[j].score
		}
		return templates[i].name < templates[j].name
	})
	for _, t := range templates[:min(32, len(templates))] {
		selected[t.name] = true
	}
	sort.Slice(regions, func(i, j int) bool {
		if regions[i].score != regions[j].score {
			return regions[i].score > regions[j].score
		}
		return regions[i].name < regions[j].name
	})
	for _, region := range regions[:min(max(catalog.NativeRegions, 0), len(regions))] {
		selected[region.name] = true
	}
	return selected
}
