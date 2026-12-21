package promote

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// A shared tail is invisible to the direct-call census. Prefer small
// dispatchers reached by several selected routines, within
// the existing budget. Never force a variant or broaden reachability.
func (p *Program) sharedDispatch(selected *Program) map[*routine]bool {
	count := map[*routine]int{}
	for _, r := range p.order {
		if r.reason != "" || r.piece != 0 || selected.routines[r.Key] == nil || selected.routines[r.Key].reason != "" {
			continue
		}
		seen := map[*routine]bool{}
		for i, tails := range r.tails {
			if !r.owned(i) {
				continue
			}
			for _, t := range tails {
				if !t.long && !t.piece && t.target != nil && !seen[t.target] {
					count[t.target]++
					seen[t.target] = true
				}
			}
		}
	}
	shared := map[*routine]bool{}
	for t, n := range count {
		if n < 3 || t.reason != "" || t.Hooked || t.covered() > 24 {
			continue
		}
		for i, b := range t.Blocks {
			if t.owned(i) && b.Indirect == 0x7c {
				shared[t] = true
			}
		}
	}
	return shared
}

// PredictDispatch uses ROM only to predict selector zero. The emitted
// transfer verifies the live word and widths before skipping the lookup.
func (p *Program) PredictDispatch(word func(byte, uint16) (uint16, bool)) {
	for _, r := range p.order {
		if r.reason != "" || r.Hooked {
			continue
		}
		for i, b := range r.Blocks {
			if !r.owned(i) || b.Indirect != 0x7c || b.Operand == 0xffff {
				continue
			}
			addr, ok := word(byte(r.bank()), b.Operand)
			if !ok {
				continue
			}
			f := r.checked(i)
			m, x := r.run(i, &f, nil)
			t := p.routines[ir.HandlerKey{Address: r.bank()<<16 | uint32(addr), M: m, X: x}]
			if t == nil || t.Hooked || t.reason != "" || !t.reach.pointed || t.piece != 0 || t.returns == 0 {
				continue
			}
			if r.predicted == nil {
				r.predicted = map[int]*routine{}
			}
			r.predicted[i] = t
		}
	}
}
