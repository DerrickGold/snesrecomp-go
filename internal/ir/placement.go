package ir

import "sort"

// RunPriority is attached to a complete, surviving run. A graph hint may
// change placement but never the proof that the run can execute directly.
type RunPriority struct {
	Preferred bool
	Secondary int // operations outside the original direct handler table
}

type PlacementStats struct {
	Candidates, Helpers, Units, Sites, Steps, Secondary int
}

// priceRun estimates incremental code and ranking benefit, not target cycles.
// Count the complete replacement including entry/exit, live parameters at
// each caller, bus handoffs and flag work. Do not discount a caller just
// because multiple width variants share its instruction sequence.
func priceRun(p WholeRun, in []RunCandidate, hints []RunPriority) (units, benefit int) {
	sample := in[p.Runs[0]]
	units = 4 + 2*len(p.Parameters)
	for _, record := range sample.Records {
		cost := HandlerUnits(record.Ops, 0)
		if cost == 0 {
			return 0, 0
		}
		units += cost
	}
	for _, index := range p.Runs {
		r, h := in[index], hints[index]
		// A pointer is already passed to the executor. One replacement
		// argument can use that slot. Additional ones increase caller code.
		units += max(0, len(p.Parameters)-1) * r.References
		weight := min(r.References, 4)
		if r.InLoop {
			weight *= 2
		}
		if h.Preferred {
			weight *= 4
		}
		// Entry and stop are removed even from a short run. A secondary
		// operation also avoids the out-of-line call and the cursor return.
		benefit += weight * (2 + len(r.Records) + 2*h.Secondary)
	}
	return
}

// PlaceWholeRuns ranks only whole-run plans already admitted by the normal
// binding and profitability checks. The unit budget is a static estimate.
// A target still has to check the actual linked footprint.
func PlaceWholeRuns(plans []WholeRun, in []RunCandidate, hints []RunPriority, limit, budget int) ([]WholeRun, PlacementStats) {
	var stats PlacementStats
	if len(in) != len(hints) || limit <= 0 || budget <= 0 {
		return nil, stats
	}
	type choice struct{ index, units, benefit int }
	var choices []choice
	for i, p := range plans {
		units, benefit := priceRun(p, in, hints)
		if units <= 0 || benefit <= 0 || units > budget {
			continue
		}
		choices = append(choices, choice{i, units, benefit})
	}
	stats.Candidates = len(choices)
	sort.SliceStable(choices, func(i, j int) bool {
		a, b := choices[i], choices[j]
		lhs, rhs := int64(a.benefit)*int64(b.units), int64(b.benefit)*int64(a.units)
		if lhs != rhs {
			return lhs > rhs
		}
		return a.units < b.units
	})
	var selected []WholeRun
	for _, v := range choices {
		if len(selected) >= limit {
			break
		}
		if v.units > budget-stats.Units {
			continue
		}
		p := plans[v.index]
		selected = append(selected, p)
		stats.Helpers++
		stats.Units += v.units
		for _, n := range p.Runs {
			stats.Sites += in[n].References
			stats.Steps += in[n].References * len(in[n].Records)
			stats.Secondary += in[n].References * hints[n].Secondary
		}
	}
	return selected, stats
}

// HandlerDemand is computed from the remaining packed graph only. Each
// physical encoding has a stable index and a nonnegative size estimate.
type HandlerDemand struct{ Weight, Units int }
type HandlerExchange struct{ Primary, Secondary int }

// PlaceHandlers trades a direct handler only for a more valuable one of
// no greater estimated size. Preserve the original hot prefix, stable ties
// and IDs outside the caller-provided short range. Each slot moves once.
func PlaceHandlers(d []HandlerDemand, primary, swaps int) []HandlerExchange {
	if primary < 1 || primary >= len(d) || swaps <= 0 {
		return nil
	}
	type move struct {
		HandlerExchange
		gain int
	}
	var moves []move
	for i := primary / 2; i < primary; i++ {
		for j := primary; j < len(d); j++ {
			if d[j].Units > 0 && d[i].Units >= d[j].Units && d[j].Weight > d[i].Weight {
				moves = append(moves, move{HandlerExchange{i, j}, d[j].Weight - d[i].Weight})
			}
		}
	}
	sort.SliceStable(moves, func(i, j int) bool { return moves[i].gain > moves[j].gain })
	taken := make([]bool, len(d))
	var out []HandlerExchange
	for _, m := range moves {
		if taken[m.Primary] || taken[m.Secondary] {
			continue
		}
		out = append(out, m.HandlerExchange)
		taken[m.Primary], taken[m.Secondary] = true, true
		if len(out) == swaps {
			break
		}
	}
	return out
}

// HandlerUnits charges for operands, state changes and a possible bus
// handoff. Leave control transfers and unsupported forms in place.
func HandlerUnits(ops []Op, operands int) int {
	if len(ops) == 0 {
		return 0
	}
	units := 3 + operands*2
	for _, op := range ops {
		e, ok := scalarEffects(op)
		if !ok {
			return 0
		}
		units += 1 + stateFields(e.write)
		if e.bus {
			units += 7
		}
		if e.decimal || e.modifyMemory {
			units += 4
		}
	}
	return units
}
