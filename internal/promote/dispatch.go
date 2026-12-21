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
			t.dispatchHandler = true
		}
	}
}

// dispatchStores finds a straight sequence of indexed STZ operations in
// a predicted handler. Prove the full byte range before the first write.
// On a miss that original block can still perform the whole sequence.
func (r *routine) dispatchStores() map[*Instr]int {
	incoming := make([]int, len(r.Blocks))
	incoming[r.Entry]++
	for _, b := range r.Blocks {
		for _, e := range b.Next {
			if e.Target >= 0 {
				incoming[e.Target]++
			}
		}
	}
	result := map[*Instr]int{}
	for start := range r.Blocks {
		i := start
		var run []*Instr
		var base ir.SegRef
		size := 0
		for len(run) < 8 {
			b := &r.Blocks[i]
			if !r.owned(i) || len(b.Code) == 0 || b.X != 0 || b.Poll != "" || r.yields(i) || r.in[i].free || r.host[i] != hostMaybe {
				break
			}
			ins := &b.Code[0]
			if _, used := result[ins]; used || len(ins.Ops) != 2 {
				break
			}
			zero, k := ins.Ops[0].(ir.ConstI)
			store, a := ins.Ops[1].(ir.Write)
			s := store.Seg
			if !k || !a || zero.Value != 0 || store.Src != zero.Out || (store.Width != 1 && store.Width != 2) {
				break
			}
			if s.Kind != ir.Direct || s.Index == nil || s.AddressParameter != nil || s.Bank != nil || s.Offset > 255 {
				break
			}
			if i == start {
				base = s
			} else if *base.Index != *s.Index || s.Offset != base.Offset+uint32(size) {
				break
			}
			f := r.checked(i)
			if p, ok := f.classify(s, store.Width); !ok || p.kind != placeChecked {
				break
			}
			run = append(run, ins)
			size += store.Width
			if len(b.Code) != 1 || len(b.Next) != 1 || b.Table != nil || b.Indirect != 0 || r.calls[i].kind != callNone || r.leaves[i] != leaveNone {
				break
			}
			next := b.Next[0].Target
			if next < 0 || next == start || incoming[next] != 1 || r.mismatched(i, next) {
				break
			}
			i = next
		}
		if len(run) >= 3 {
			for _, ins := range run {
				result[ins] = 0
			}
			result[run[0]] = size
		}
	}
	return result
}
