package ir

// StateVertex is the transfer contract of an IR block. Observe describes
// state visible to an external successor. A terminal is never inferred to
// be dead just because there are no local successors.
type StateVertex struct {
	Use, Def, Observe ContinuationState
	Next              []int
	In, Out           ContinuationState
}

// SolveState is the common backwards solver for ordinary IR and specialized
// call contexts. Ordinary blocks start fully live. Private copies start with
// only the fields their exit contracts expose. Each input edge sees the union of all
// possible continuations, including public entries and exceptional exits.
func SolveState(v []StateVertex) {
	incoming := make([][]int, len(v))
	work := make([]int, len(v))
	queued := make([]bool, len(v))
	for i := range v {
		work[i], queued[i] = i, true
		for _, dst := range v[i].Next {
			incoming[dst] = append(incoming[dst], i)
		}
	}
	for len(work) > 0 {
		i := work[len(work)-1]
		work = work[:len(work)-1]
		queued[i] = false
		b := &v[i]
		out := b.Observe
		for _, dst := range b.Next {
			out |= v[dst].In
		}
		b.Out = out
		in := b.Use | (out &^ b.Def)
		if in != b.In {
			b.In = in
			for _, src := range incoming[i] {
				if !queued[src] {
					queued[src] = true
					work = append(work, src)
				}
			}
		}
	}
}

// StateFacts keeps the solver's packed-P dependencies until the codegen
// boundary.
type StateFacts struct {
	In, Out ContinuationState
	Removed int `json:",omitempty"`
	Cross   int `json:",omitempty"`
	Cascade int `json:",omitempty"`
	Erased  int `json:",omitempty"`
}

// StateDefinitions counts field definitions. A packed P update and
// a mirror write are distinct. Never count an unknown effect.
func StateDefinitions(ins []Op) int {
	if len(ins) == 0 || !stateInstruction(ins) {
		return 0
	}
	n := 0
	for _, op := range ins {
		_, def := liveEffects(op)
		n += fieldCount(CPUFields(def))
	}
	return n
}

// EliminateState runs on the entire ordinary CFG. No loop, single-entry or
// call proof is required. Opaque effects cut the analysis at the instruction
// that observes the CPU. Once that effect returns, the next instruction is
// free to start a new chain. Re-solve when a dead consumer disappears: its
// inputs can now die arbitrarily far back, including around a loop.
func (f RoutineFlow) EliminateState(blocked []bool, accept func(block, instruction int, ops []Op) bool) ([][]StateRewrite, []StateFacts) {
	if blocked != nil && len(blocked) != len(f.Blocks) {
		return nil, nil
	}
	copyFlow := f
	copyFlow.Blocks = append([]FlowBlock(nil), f.Blocks...)
	facts := make([]StateFacts, len(f.Blocks))
	edits := make([][]StateRewrite, len(f.Blocks))
	for pass := 0; ; pass++ {
		v := copyFlow.scalarGraph(blocked, edits)
		changed := false
		for i, b := range copyFlow.Blocks {
			if blocked != nil && blocked[i] {
				facts[i].In, facts[i].Out = stateAll, stateAll
				continue
			}
			info := &facts[i]
			info.In, info.Out = v[i].In, v[i].Out
			n, local := copyFlow.PackedBody(i)
			live, isolated := v[i].Out, stateAll
			if !local {
				n = len(b.Instructions)
			} else if len(b.Exit.Edges) == 2 {
				live |= changedField(b.Instructions[n][0].(CondBranch).Flag)
			}
			for j := n - 1; j >= 0; j-- {
				ins := b.Instructions[j]
				if len(ins) == 0 && edits[i] != nil && edits[i][j].Changed {
					continue
				}
				step, before := pruneScalar(ins, live, accept != nil)
				standalone, prior := step, before
				if live != isolated {
					standalone, prior = pruneScalar(ins, isolated, accept != nil)
				}
				live, isolated = before, prior
				if !step.Changed || (accept != nil && len(step.Ops) > 0 && !accept(i, j, step.Ops)) {
					continue
				}
				removed := StateDefinitions(ins) - StateDefinitions(step.Ops)
				if removed <= 0 {
					continue
				}
				if edits[i] == nil {
					edits[i] = make([]StateRewrite, n)
					copyFlow.Blocks[i].Instructions = append([][]Op(nil), b.Instructions...)
				}
				copyFlow.Blocks[i].Instructions[j] = step.Ops
				cross := max(0, StateDefinitions(standalone.Ops)-StateDefinitions(step.Ops))
				step.Cross = cross > 0 || edits[i][j].Cross
				edits[i][j] = step
				info.Removed += removed
				info.Cross += min(cross, removed)
				if pass > 0 {
					info.Cascade += removed
				}
				if len(step.Ops) == 0 {
					info.Erased++
				}
				changed = true
			}
		}
		if !changed {
			return edits, facts
		}
	}
}
