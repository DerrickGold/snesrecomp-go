package regions

import (
	"cmp"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	pricing "github.com/DerrickGold/snesrecomp-go/internal/ir/cost"
	"slices"
)

// Profile counts entries at the guest header with exact register widths.
// Limit bounds distinct specialized headers, not linked machine-code bytes.
type Profile struct {
	Limit int
	Hits  map[ir.HandlerKey]uint32
}

type ProfitDecision struct {
	Key      ir.HandlerKey
	Hits     uint32
	Cost     uint32
	Selected bool
}

// Only rank legal extensions. Prefer observed entries per unit of estimated
// code growth. Charge all clones of a header, and use integer cross-products
// to preserve a deterministic ordering on every compiler host.
func (p *Profile) rank(plans []*StatePlan) (map[ir.HandlerKey]bool, []ProfitDecision) {
	costs := map[ir.HandlerKey]uint32{}
	for _, plan := range plans {
		if !plan.MultiExit && (plan.Memory == nil || !plan.Memory.LocalState && plan.Memory.Countdown == nil) {
			continue
		}
		cost := 1 + len(plan.Exits) + plan.StackBytes
		for _, b := range plan.Blocks {
			cost += 1 + len(b.Body)
		}
		costs[plan.Root] += uint32(cost)
	}
	decisions := make([]ProfitDecision, 0, len(costs))
	for k, cost := range costs {
		decisions = append(decisions, ProfitDecision{Key: k, Hits: p.Hits[k], Cost: cost})
	}
	slices.SortFunc(decisions, func(a, b ProfitDecision) int {
		return cmp.Or(pricing.Density(uint64(a.Hits), uint64(a.Cost), uint64(b.Hits), uint64(b.Cost)), cmp.Compare(a.Key.Address, b.Key.Address), cmp.Compare(a.Key.M, b.Key.M), cmp.Compare(a.Key.X, b.Key.X))
	})
	hot := map[ir.HandlerKey]bool{}
	for i, d := range decisions {
		if i >= p.Limit || d.Hits == 0 {
			break
		}
		hot[d.Key] = true
		decisions[i].Selected = true
	}
	return hot, decisions
}
