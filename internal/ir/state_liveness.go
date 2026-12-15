package ir

// Track mirrored flags separately from the corresponding bits in packed P.
// Only operations with explicit effect contracts can kill a definition.
// The other packed bits are never discarded by this pass.
const (
	statePN  ContinuationState = ChangedN << 4
	statePZ  ContinuationState = ChangedZ << 4
	statePC  ContinuationState = ChangedC << 4
	statePV  ContinuationState = ChangedV << 4
	stateAll                   = ChangedA | ChangedX | ChangedY | ChangedN | ChangedZ | ChangedC | ChangedV | statePN | statePZ | statePC | statePV
)

type stateTransfer struct{ use, kill ContinuationState }

// StateRewrite indexes the original instruction list. An empty replacement
// removes an entirely pure, dead instruction. Keep addressable blocks intact.
type StateRewrite struct {
	Ops                      []Op
	Changed, Rejected, Cross bool
}

func liveEffects(raw Op) (use, def ContinuationState) {
	e, ok := scalarEffects(raw)
	if !ok || e.bus || e.modifyMemory {
		return stateAll, 0
	}
	use, def = (e.read|e.index)&^ChangedP, e.write&^ChangedP
	switch v := raw.(type) {
	case SetFlag:
		def |= changedField(v.Flag) << 4
	case Transfer, SetNZ:
		def |= statePN | statePZ
	case Write:
		// Even a physical write can be observed in instrumented runtimes.
		return stateAll, 0
	}
	return use, def
}

// Validate temporary scopes and reject status, stack, hook or opaque effects.
// A bus operation is a full barrier at its precise position in an instruction.
func stateInstruction(ins []Op) bool {
	_, valid := checkScalarInstruction(ins, true, wholeAddress)
	return valid
}

func (f RoutineFlow) stateTransfer(i int, edits []StateRewrite) (stateTransfer, bool) {
	b := f.Blocks[i]
	n, local := f.PackedBody(i)
	var x stateTransfer
	if !local {
		n = len(b.Instructions)
		x.use = stateAll
	} else if len(b.Exit.Edges) == 2 {
		x.use = changedField(b.Instructions[n][0].(CondBranch).Flag)
	}
	for j := n - 1; j >= 0; j-- {
		ins := b.Instructions[j]
		if len(ins) == 0 && j < len(edits) && edits[j].Changed {
			continue
		}
		if !stateInstruction(ins) {
			x.use = stateAll
			continue
		}
		for k := len(ins) - 1; k >= 0; k-- {
			use, def := liveEffects(ins[k])
			x.use = use | (x.use &^ def)
			x.kill |= def
		}
	}
	return x, local
}

// Solve backwards to a fixed point, including loops. Start with every
// field observable. A value is dead only if every successor overwrites it
// before an observation. The fallback at a blocked entry can see everything.
func (f RoutineFlow) scalarGraph(blocked []bool, edits [][]StateRewrite) []StateVertex {
	v := make([]StateVertex, len(f.Blocks))
	for i, b := range f.Blocks {
		v[i].In = stateAll
		if blocked != nil && blocked[i] {
			v[i].Observe = stateAll
			continue
		}
		var steps []StateRewrite
		if edits != nil {
			steps = edits[i]
		}
		t, local := f.stateTransfer(i, steps)
		v[i].Use, v[i].Def = t.use, t.kill
		if local {
			for _, e := range b.Exit.Edges {
				v[i].Next = append(v[i].Next, e.Target)
			}
		} else {
			v[i].Observe = stateAll
		}
	}
	SolveState(v)
	return v
}

func (f RoutineFlow) stateExits(blocked []bool) []ContinuationState {
	v := f.scalarGraph(blocked, nil)
	out := make([]ContinuationState, len(v))
	for i := range v {
		out[i] = v[i].Out
	}
	return out
}

// The same proof feeds the native emitter and the packed dictionary. Leave
// the shared ADC/SBC implementations intact, including decimal arithmetic.
func pruneScalar(ins []Op, live ContinuationState, price bool) (StateRewrite, ContinuationState) {
	if !stateInstruction(ins) {
		return StateRewrite{Ops: ins}, stateAll
	}
	return pruneWithEffects(ins, live, price, liveEffects)
}

func pruneWithEffects(ins []Op, live ContinuationState, price bool, effects func(Op) (ContinuationState, ContinuationState)) (StateRewrite, ContinuationState) {
	var pure = true
	var needed bool
	var result StateRewrite
	result.Ops = ins
	for k := len(ins) - 1; k >= 0; k-- {
		raw := ins[k]
		use, def := effects(raw)
		dead := def &^ live
		if live&def != 0 {
			needed = true
		}
		live = use | (live &^ def)
		switch raw.(type) {
		case Read, Write, IncMem:
			pure = false
		}
		if dead == 0 {
			continue
		}
		var replace Op
		switch op := raw.(type) {
		case WriteReg, SetNZ, SetFlag:
			if dead != def {
				continue
			}
		case BitTest:
			if op.ZOnly || dead&(ChangedN|ChangedV) != (ChangedN|ChangedV) {
				continue
			}
			op.ZOnly = true
			replace = op
		case Alu:
			if op.Kind == Add || op.Kind == Sub {
				continue
			}
			// Avoid manufacturing one handler per mask of dead flags.
			if op.Kind != Compare && dead != (ChangedN|ChangedZ) {
				continue
			}
			if op.Kind == Compare && dead == def {
				continue
			}
			if price && !WorthStateChange(dead) {
				result.Rejected = true
				continue
			}
			op.Omit |= dead
			replace = op
		default:
			continue
		}
		if !result.Changed {
			result.Ops = append([]Op(nil), ins...)
			result.Changed = true
		}
		if replace == nil {
			result.Ops = append(result.Ops[:k], result.Ops[k+1:]...)
		} else {
			result.Ops[k] = replace
		}
	}
	if pure && !needed {
		result.Ops = nil
		result.Changed = true
	}
	return result, live
}

func (f RoutineFlow) PruneState(blocked []bool, price bool) [][]StateRewrite {
	if blocked != nil && len(blocked) != len(f.Blocks) {
		return nil
	}
	exits := f.stateExits(blocked)
	result := make([][]StateRewrite, len(f.Blocks))
	for i, b := range f.Blocks {
		if blocked != nil && blocked[i] {
			continue
		}
		n, local := f.PackedBody(i)
		live := exits[i]
		if !local {
			n = len(b.Instructions)
		} else if len(b.Exit.Edges) == 2 {
			live |= changedField(b.Instructions[n][0].(CondBranch).Flag)
		}
		result[i] = make([]StateRewrite, n)
		isolated := stateAll
		for j := n - 1; j >= 0; j-- {
			ins := b.Instructions[j]
			step, before := pruneScalar(ins, live, price)
			if isolated != live {
				solo, prior := pruneScalar(ins, isolated, price)
				step.Cross = step.Changed && (!solo.Changed || len(solo.Ops) != len(step.Ops) || OperationKey(solo.Ops) != OperationKey(step.Ops))
				isolated = prior
			} else {
				isolated = before
			}
			result[i][j], live = step, before
		}
	}
	return result
}

// ValidOmissions is also checked by the scalar planners and final backend.
// ADC/SBC and malformed compare forms cannot opt out of any outputs.
func (op Alu) ValidOmissions() bool {
	if op.Omit == 0 {
		return true
	}
	flags := ChangedN | ChangedZ
	switch op.Kind {
	case And, Or, Xor:
		return op.Out != nil && op.Omit&^flags == 0
	case Compare:
		flags |= ChangedC
		return op.Out == nil && op.Omit&^flags == 0 && op.Omit != flags
	}
	return false
}
