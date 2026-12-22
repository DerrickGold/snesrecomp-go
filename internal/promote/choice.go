package promote

import (
	"cmp"
	pricing "github.com/DerrickGold/snesrecomp-go/internal/ir/cost"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Choice limits which routines get a fast body. The others keep their ordinary
// one, and fast code calls them as it calls any routine without a fast body.
type Choice struct {
	// Limited turns Budget on: the most guest instructions that fast bodies
	// may hold together. The planner spends it on the routines that run most
	// by its own estimate, see weigh.
	Limited bool
	Budget  int
	// Optional specialization of the selected promoted bodies.
	PredicateIR bool
	Beam        bool // Batch unobservable reads of a stable beam status.
	Dispatch    bool // Refill spare budget with shared indexed tails.
	Leaves      bool // Inline balanced leaves.
	Returns     bool // Guard read-only paths to early returns.
	Records     bool // Coalesce indexed reads of resident ROM.
	LoopRecords bool // Reuse residency checks across fixed-stride loops.
	// Always and Never name routines. Always comes out of the budget first, and
	// may exceed it. A nil function names none.
	Always, Never func(ir.HandlerKey) bool
}

// The reasons in the report for a routine that could have had a fast body.
const (
	leftByBudget = "left_out:budget"
	leftByName   = "left_out:list"
)

// PlanChoice is Plan for the routines of a choice.
func PlanChoice(units []*Unit, canonical func(byte) byte, choice Choice) *Program {
	result := selectBodies(units, canonical, choice)
	for _, r := range result.order {
		r.leavesEnabled, r.recordsEnabled = choice.Leaves, choice.Records
		r.returnsEnabled = choice.Returns
		r.loopRecords = choice.LoopRecords
		r.beam = choice.Beam
		r.predicateIR = choice.PredicateIR
	}
	return result
}

func selectBodies(units []*Unit, canonical func(byte) byte, choice Choice) *Program {
	p := settle(units, canonical, nil)
	p.Usage = p.usage()
	if !choice.Limited && choice.Never == nil {
		return p
	}
	ranked, out := p.ranked(choice), map[ir.HandlerKey]string{}
	for _, r := range p.order {
		if choice.never(r.Key) && r.reason == "" && r.piece == 0 {
			out[r.Key] = leftByName
		}
	}
	// Routines share some of their code, so what a set of them takes is only
	// known once it is planned. Aim lower until it fits.
	for room := choice.Budget; ; {
		if choice.Limited {
			budget := pricing.Budget(room)
			for _, r := range ranked {
				n := r.covered()
				if !budget.Reserve(n, choice.always(r.Key)) {
					out[r.Key] = leftByBudget
				}
			}
		}
		q := p
		if len(out) != 0 {
			q = settle(units, canonical, out)
			q.Usage = q.usage()
			// The planner knows no addresses in the ones left out.
			q.Usage.RAM, q.Usage.Hardware = p.Usage.RAM, p.Usage.Hardware
		}
		over := q.Covered() - choice.Budget
		if !choice.Limited || over <= 0 || room <= 0 {
			// Sharing can make the final plan smaller than the sum of the
			// independent estimates. Try one bounded refill using the exact
			// remaining space. Reject the whole refill if the new cuts exceed it.
			if choice.Dispatch && choice.Limited && over < 0 {
				spare := pricing.Budget(-over)
				candidates := p.sharedDispatch(q)
				before := spare
				for _, t := range ranked {
					if !candidates[t] || out[t.Key] != leftByBudget || !spare.Reserve(t.covered(), false) {
						continue
					}
					delete(out, t.Key)
				}
				if spare != before {
					extra := settle(units, canonical, out)
					if extra.Covered() <= choice.Budget {
						extra.Usage = extra.usage()
						extra.Usage.RAM, extra.Usage.Hardware = p.Usage.RAM, p.Usage.Hardware
						return extra
					}
				}
			}
			return q
		}
		room -= max(over, choice.Budget/64, 1)
	}
}

func (c Choice) always(key ir.HandlerKey) bool { return c.Always != nil && c.Always(key) }
func (c Choice) never(key ir.HandlerKey) bool  { return c.Never != nil && c.Never(key) }

// ranked lists what may go into a budget, the routines that are worth most
// for their size first.
func (p *Program) ranked(choice Choice) []*routine {
	worth := map[*routine]float64{}
	var out []*routine
	for i, r := range p.order {
		if r.reason == "" && r.piece == 0 && !choice.never(r.Key) {
			worth[r] = p.Usage.Routines[i].Weight
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b *routine) int {
		if x, y := choice.always(a.Key), choice.always(b.Key); x != y {
			if x {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(worth[b], worth[a]), cmp.Compare(a.Key.Address, b.Key.Address), cmp.Compare(a.Key.M, b.Key.M), cmp.Compare(a.Key.X, b.Key.X))
	})
	return out
}

// Covered counts the guest instructions in all fast bodies.
func (p *Program) Covered() int {
	n := 0
	for _, r := range p.order {
		n += r.covered()
	}
	return n
}

func (r *routine) covered() int {
	n := 0
	for i := range r.Blocks {
		if r.reason == "" && r.owned(i) {
			n += len(r.Blocks[i].Code)
		}
	}
	return n
}
