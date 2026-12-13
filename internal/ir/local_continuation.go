package ir

// ContinuationState tracks only scalar CPU fields modified between the entry
// and an exit of a checked local region. Packed P and its live mirrors are
// separate: arithmetic can replace the mirrors without replacing P.
type ContinuationState uint16

const (
	ChangedA ContinuationState = 1 << iota
	ChangedX
	ChangedY
	ChangedP
	ChangedN
	ChangedZ
	ChangedC
	ChangedV
)

func (s ContinuationState) Has(r Reg) bool {
	return s&changedField(r) != 0
}

func changedField(r Reg) ContinuationState {
	switch r {
	case A:
		return ChangedA
	case X:
		return ChangedX
	case Y:
		return ChangedY
	case P:
		return ChangedP
	case N:
		return ChangedN
	case ZF:
		return ChangedZ
	case C:
		return ChangedC
	case V:
		return ChangedV
	}
	return 0
}

// Only called on operations admitted by the WRAM block proof. Unknown
// effects reject the optimization even if that proof is extended later.
func continuationChanges(body [][]Op) (ContinuationState, bool) {
	var mask ContinuationState
	for _, ins := range body {
		for _, raw := range ins {
			e, ok := scalarEffects(raw)
			if !ok {
				return 0, false
			}
			mask |= e.write
		}
	}
	return mask, true
}

// Each step can be entered from multiple earlier steps. The guard miss
// exits before its first instruction, while ordinary exits see its writes.
type ContinuationCommit struct{ Before, After ContinuationState }

// LocalContinuations includes short read-only and straight-line local
// continuations. It shares the exact target, width and memory proofs with
// WRAMRegions. Loops keep the existing bounded restart contract.
func (f RoutineFlow) LocalContinuations() []WRAMRegion {
	return f.wramRegions(localPaths)
}

// planContinuation treats edges to earlier nodes as ordinary exits, matching
// the scalar emitter. A real loop back to the entry needs a fixed point.
func (f RoutineFlow) planContinuation(r *WRAMRegion, hoist bool) bool {
	n := len(r.Nodes)
	index := make(map[int]int, n)
	change := make([]ContinuationState, n)
	r.Commit = make([]ContinuationCommit, n)
	for j, id := range r.Nodes {
		index[id] = j
		c, ok := continuationChanges(f.Blocks[id].Instructions[:r.Blocks[j].Body])
		if !ok {
			return false
		}
		change[j] = c
	}
	for {
		again := false
		for j, id := range r.Nodes {
			out := r.Commit[j].Before | change[j]
			r.Commit[j].After = out
			for _, edge := range f.Blocks[id].Exit.Edges {
				k, inside := index[edge.Target]
				if !inside || (k <= j && !(r.Cycle && k == 0)) {
					continue
				}
				if out&^r.Commit[k].Before != 0 {
					r.Commit[k].Before |= out
					if k == 0 {
						again = true
					}
				}
			}
		}
		if !again {
			break
		}
	}

	// Shared paths may be entered directly at an interior block.
	// Its checks cannot be hoisted to a header that may be bypassed.
	if r.Cycle || !hoist {
		return true
	}
	// D and DB are invariant. Combine checks using the strictest limit
	// per entry-relative expression, even on different arms. Never move
	// an index test above a path that could have replaced its operand.
	// A failed speculative check simply takes the intact original entry.
	guards := make([]WRAMGuard, 0)
	for j := range r.Blocks {
		b := &r.Blocks[j]
		r.Blocks[0].CheckDB = r.Blocks[0].CheckDB || b.CheckDB
		if j != 0 {
			b.CheckDB = false
		}
		var local []WRAMGuard
		for _, g := range b.Guards {
			if r.Commit[j].Before.Has(g.Index) {
				local = append(local, g)
			} else {
				guards = mergeWRAMGuard(guards, g)
			}
		}
		b.Guards = local
	}
	r.Blocks[0].Guards = guards
	return true
}
