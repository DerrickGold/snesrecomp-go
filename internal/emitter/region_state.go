package emitter

import (
	"fmt"
	"slices"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

type statePlacement struct {
	plan  *regions.StatePlan
	start decoder.DecodeKey
	ends  []decoder.DecodeKey
	pins  []int
}

// Use full keys in the owning function. The compact pass can reorder or
// consume interior blocks. Keep the public entry and every continuation addressable.
func statePlacements(c *codegen.CompactCatalog, owner ir.HandlerKey, order []decoder.DecodeKey) []statePlacement {

	var out []statePlacement
plans:
	for _, p := range c.RegionState[owner] {
		key := func(h ir.HandlerKey) decoder.DecodeKey {
			return decoder.DecodeKey{PC: h.Address, M: h.M, X: h.X, PDepth: p.PDepth, PStack: p.PStack}
		}
		at := statePlacement{plan: p, start: key(p.Root)}
		if len(p.Exits) == 0 {
			at.ends = []decoder.DecodeKey{key(p.End)}
		} else {
			for _, e := range p.Exits {
				at.ends = append(at.ends, key(e.Key))
			}
		}
		for _, k := range append([]decoder.DecodeKey{at.start}, at.ends...) {
			i := slices.Index(order, k)
			if i < 0 {
				continue plans
			}
			at.pins = append(at.pins, i)
		}
		if c.Semantic.RegionProfit && !p.WorthCloning() {
			c.NoteSemantic("REGION_CLONE_SKIPPED", p.Root.Address)
			continue
		}
		out = append(out, at)
	}
	return out
}

func pinState(list []statePlacement, blocked []bool) {
	for _, p := range list {
		for _, i := range p.pins {
			blocked[i] = true
		}
	}
}

func emitRegionState(c *codegen.CompactCatalog, list []statePlacement, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string) error {
	for _, p := range list {
		if !slices.Contains(order, p.start) || slices.ContainsFunc(p.ends, func(k decoder.DecodeKey) bool { return !slices.Contains(order, k) }) {
			continue
		}
		name, err := c.RegionHelper(p.plan)
		if err != nil {
			return err
		}
		guard := fmt.Sprintf("if (%s(cpu, _entry_s)) { goto %s; }", name, label(p.ends[0]))
		if dp := p.plan.Dispatch; dp != nil {
			guard = fmt.Sprintf("if (_hrv && %s(cpu, _entry_s, %du)) { goto %s; }", name, dp.Entry, label(p.ends[0]))
		}
		if len(p.ends) > 1 {
			var dispatch strings.Builder
			fmt.Fprintf(&dispatch, "switch (%s(cpu, _entry_s)) {", name)
			for i, to := range p.ends {
				fmt.Fprintf(&dispatch, " case %d: goto %s;", i+1, label(to))
			}
			dispatch.WriteString(" default: break; }")
			guard = dispatch.String()
		}
		lines[p.start] = append([]string{guard}, lines[p.start]...)
	}
	return nil
}
