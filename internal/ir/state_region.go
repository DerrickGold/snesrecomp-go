package ir

// A region can have internal forward edges, a bounded back edge, alternate
// entry labels, and a restart before a block's first instruction. The caller
// supplies only the edges that stay inside the optimized copy.
type StateBlock struct {
	Body   [][]Op
	Flag   Reg
	Guards []WRAMGuard
	Next   []int
}

type RegionState struct {
	Inputs ContinuationState
	Commit []ContinuationCommit
}

// PlanRegionState propagates both "may have written" (union) and "must
// have written" (intersection). A join may commit a value defined on only
// one arm, in which case the untouched arm must retain the original input.
func PlanRegionState(nodes []StateBlock, alternateEntries bool) *RegionState {
	return planRegionState(nodes, alternateEntries, false)
}

func planRegionState(nodes []StateBlock, alternateEntries, callEffects bool) *RegionState {
	n := len(nodes)
	if n == 0 {
		return nil
	}
	plan := &RegionState{Commit: make([]ContinuationCommit, n)}
	reads, writes := make([]ContinuationState, n), make([]ContinuationState, n)
	must := make([]ContinuationState, n)
	seen := make([]bool, n)
	for i, b := range nodes {
		seen[i] = i == 0 || alternateEntries
		for _, g := range b.Guards {
			reads[i] |= changedField(g.Index)
		}
		for _, ins := range b.Body {
			if p, ok := CallStackOp(ins); callEffects && ok {
				read, write := p.effects()
				reads[i] |= read &^ writes[i]
				writes[i] |= write
				continue
			}
			if callEffects && isWidthChange(ins) {
				reads[i] |= modeInputs &^ writes[i]
				writes[i] |= modeOutputs
				continue
			}
			for _, op := range ins {
				e, ok := scalarEffects(op)
				if !ok {
					return nil
				}
				reads[i] |= (e.read | e.index) &^ writes[i]
				writes[i] |= e.write
			}
		}
		reads[i] |= changedField(b.Flag) &^ writes[i]
	}
	for changed := true; changed; {
		changed = false
		for i, b := range nodes {
			if !seen[i] {
				continue
			}
			after := plan.Commit[i].Before | writes[i]
			plan.Commit[i].After = after
			for _, j := range b.Next {
				if j < 0 || j >= n {
					return nil
				}
				before, def := plan.Commit[j].Before|after, must[i]|writes[i]
				if seen[j] {
					def &= must[j]
				}
				if !seen[j] || before != plan.Commit[j].Before || def != must[j] {
					plan.Commit[j].Before, must[j], seen[j], changed = before, def, true, true
				}
			}
		}
	}
	for i := range nodes {
		if !seen[i] {
			return nil
		}
		plan.Inputs |= (reads[i] | plan.Commit[i].Before) &^ must[i]
	}
	return plan
}

func (s *LeafSummary) StatePlan() *RegionState {
	if s.Graph == nil {
		return PlanRegionState([]StateBlock{{Body: s.Body}}, false)
	}
	nodes := make([]StateBlock, len(s.Graph.Nodes))
	for i, b := range s.Graph.Nodes {
		nodes[i].Body = b.Body
		if b.Next >= 0 {
			nodes[i].Next = append(nodes[i].Next, b.Next)
		}
		if b.Branch != nil {
			nodes[i].Flag = b.Branch.Flag
			if b.Taken >= 0 {
				nodes[i].Next = append(nodes[i].Next, b.Taken)
			}
		}
	}
	p := planRegionState(nodes, false, s.Graph.Status || s.Graph.RegisterStack)
	if p != nil && s.Graph.CopyGuard {
		p.Inputs |= ChangedX | ChangedY
		for i := range p.Commit {
			p.Commit[i].After |= ChangedX | ChangedY
		}
	}
	return p
}

// A declined edge must be able to restart without any visible work.
// Defer pushing the return image only past a register-only prefix with
// exactly one successful successor. A load might alias the guest stack.
func (g *LeafGraph) DeferredStack() int {
	if g == nil || !g.Partial || len(g.Nodes) == 0 {
		return 0
	}
	root := g.Nodes[0]
	if root.Branch == nil {
		return 0
	}
	next := root.Next
	if next == LeafFallback {
		next = root.Taken
	} else if root.Taken != LeafFallback {
		return 0
	}
	if next <= 0 || next >= len(g.Nodes) {
		return 0
	}
	for _, ins := range root.Body {
		for _, op := range ins {
			switch op.(type) {
			case Read, Write, IncMem:
				return 0
			}
			if _, ok := scalarEffects(op); !ok {
				return 0
			}
		}
	}
	for _, n := range g.Nodes[1:] {
		if n.Next == LeafFallback || n.Branch != nil && n.Taken == LeafFallback {
			return 0
		}
	}
	return next
}
