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
func SolveState(v []StateVertex) { NewStateSolver(v) }

// StateSolver retains reverse edges across transfer edits. The caller owns
// the vertices. Build a new solver if the topology changes.
type StateSolver struct {
	vertices []StateVertex
	incoming [][]int
}

func NewStateSolver(v []StateVertex) *StateSolver {
	incoming := make([][]int, len(v))
	work := make([]int, len(v))
	queued := make([]bool, len(v))
	for i := range v {
		work[i], queued[i] = i, true
		for _, dst := range v[i].Next {
			incoming[dst] = append(incoming[dst], i)
		}
	}
	s := &StateSolver{vertices: v, incoming: incoming}
	s.solve(work, queued)
	return s
}

// Invalidate recomputes the reverse closure, leaving unrelated solutions
// intact. Reset even unchanged predecessors to the initial lattice bound.
// A cycle can otherwise support a stale fact after its last use disappears.
func (s *StateSolver) Invalidate(dirty []int, initial ContinuationState) {
	queued := make([]bool, len(s.vertices))
	work := make([]int, 0, len(dirty))
	enqueue := func(i int) {
		if !queued[i] {
			work = append(work, i)
			queued[i] = true
			s.vertices[i].In = initial
		}
	}
	for _, i := range dirty {
		enqueue(i)
	}
	for j := 0; j < len(work); j++ {
		for _, i := range s.incoming[work[j]] {
			enqueue(i)
		}
	}
	s.solve(work, queued)
}

func (s *StateSolver) solve(work []int, queued []bool) {
	v, incoming := s.vertices, s.incoming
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

// PruneState preserves the single-round liveness policy.
func (f RoutineFlow) PruneState(blocked []bool, price bool) [][]StateRewrite {
	return f.PruneStateOnce(blocked, price, nil)
}

// PruneStateOnce applies the first round, including the optional template
// selection used when accounting for the live pass alone.
func (f RoutineFlow) PruneStateOnce(blocked []bool, price bool, accept func(block, instruction int, ops []Op) bool) [][]StateRewrite {
	edits, _ := f.rewriteState(blocked, price, accept, false)
	return edits
}

// EliminateState preserves the original convention that a selection hook
// also enables the local minimum-saving check.
func (f RoutineFlow) EliminateState(blocked []bool, accept func(block, instruction int, ops []Op) bool) ([][]StateRewrite, []StateFacts) {
	return f.OptimizeState(blocked, accept != nil, accept)
}

// OptimizeState iterates over the ordinary CFG until no accepted edit
// exposes another dead consumer. The price check and the template policy
// are independent. Whole instruction erasure needs no new template.
func (f RoutineFlow) OptimizeState(blocked []bool, price bool, accept func(block, instruction int, ops []Op) bool) ([][]StateRewrite, []StateFacts) {
	return f.rewriteState(blocked, price, accept, true)
}

func (f RoutineFlow) rewriteState(blocked []bool, price bool, accept func(int, int, []Op) bool, iterate bool) ([][]StateRewrite, []StateFacts) {
	if blocked != nil && len(blocked) != len(f.Blocks) {
		return nil, nil
	}
	var facts []StateFacts
	if iterate {
		facts = make([]StateFacts, len(f.Blocks))
	}
	edits := make([][]StateRewrite, len(f.Blocks))
	v := f.stateVertices(blocked)
	solver := NewStateSolver(v)
	var dirty []int
	for pass := 0; ; pass++ {
		dirty = dirty[:0]
		for i, b := range f.Blocks {
			if iterate {
				facts[i].In, facts[i].Out = v[i].In, v[i].Out
			}
			if blocked != nil && blocked[i] {
				continue
			}
			n, local := f.PackedBody(i)
			live, isolated := v[i].Out, stateAll
			if !local {
				n = len(b.Instructions)
			} else if len(b.Exit.Edges) == 2 {
				live |= changedField(b.Instructions[n][0].(CondBranch).Flag)
			}
			if !iterate {
				// Existing one-round callers also inspect unchanged instructions.
				edits[i] = make([]StateRewrite, n)
			}
			for j := n - 1; j >= 0; j-- {
				ins, erased := currentStateOps(b.Instructions[j], edits[i], j)
				if erased {
					continue
				}
				step, before := pruneScalar(ins, live, price)
				standalone, prior := step, before
				different := live != isolated
				if different {
					standalone, prior = pruneScalar(ins, isolated, price)
				}
				live, isolated = before, prior
				if step.Changed && accept != nil && len(step.Ops) > 0 && !accept(i, j, step.Ops) {
					// A declined rewrite still consumes all its original inputs.
					step.Changed, step.Ops = false, ins
				}
				if !iterate {
					step.First = step.Changed
					step.Cross = different && step.Changed && (!standalone.Changed || len(standalone.Ops) != len(step.Ops) || OperationKey(standalone.Ops) != OperationKey(step.Ops))
					edits[i][j] = step
					continue
				}
				if !step.Changed && !step.Rejected {
					continue
				}
				if edits[i] == nil {
					edits[i] = make([]StateRewrite, n)
				}
				dst := &edits[i][j]
				dst.Rejected = dst.Rejected || step.Rejected
				if !step.Changed {
					continue
				}

				// Charge only the improvement over the last accepted form.
				// Each edit must reduce the number of definitions or operations.
				left := StateDefinitions(step.Ops)
				removed := StateDefinitions(ins) - left
				if removed < 0 || removed == 0 && len(ins) <= len(step.Ops) {
					continue
				}
				cross := min(removed, max(0, StateDefinitions(standalone.Ops)-left))
				dst.Ops, dst.Changed = step.Ops, true
				dst.First = dst.First || pass == 0
				dst.Cascade = dst.Cascade || pass > 0
				dst.Cross = dst.Cross || cross > 0
				info := &facts[i]
				info.Removed += removed
				info.Cross += cross
				if pass > 0 {
					info.Cascade += removed
				}
				if len(step.Ops) == 0 {
					info.Erased++
				}
				if len(dirty) == 0 || dirty[len(dirty)-1] != i {
					dirty = append(dirty, i)
				}
			}
		}
		if len(dirty) == 0 {
			return edits, facts
		}
		for _, i := range dirty {
			t, _ := f.stateTransfer(i, edits[i])
			v[i].Use, v[i].Def = t.use, t.kill
		}
		solver.Invalidate(dirty, stateAll)
	}
}
