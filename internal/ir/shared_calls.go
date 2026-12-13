package ir

// RefineCall runs after nested composition and the original cost decision.
// Work on private instruction lists. Keep the complete entry preflight and
// the original route for rollback, even if a particular read disappears.
func (s *LeafSummary) RefineCall() *LeafSummary {
	result := *s
	g := LeafGraph{Nodes: []LeafNode{{Body: s.Body, Next: LeafReturn}}}
	if s.Graph != nil {
		g = *s.Graph
		g.Nodes = append([]LeafNode(nil), s.Graph.Nodes...)
	}
	result.Graph = &g
	for {
		changed := false
		count := 0
		for i := range g.Nodes {
			n := &g.Nodes[i]
			var body [][]Op
			for ins := n.Body; len(ins) > 0; {
				merged, k := forwardWRAM(ins, true, true)
				if k == 0 {
					merged, k = ins[0], 1
				} else {
					changed = true
				}
				body = append(body, merged)
				ins = ins[k:]
			}
			count += len(body)
			n.Body = body
		}
		if len(g.Nodes) > 1 {
			g = *result.ForwardProofReads().Graph
			for _, n := range g.Nodes {
				count -= len(n.Body)
			}
			changed = changed || count > 0
		}
		if g.pruneCallState() {
			changed = true
		}
		// Every rewrite removes an instruction, memory access or flag
		// definition. No rewrite reintroduces any of these.
		if !changed {
			break
		}
	}
	if s.Graph == nil {
		result.Graph = nil
		result.Body = g.Nodes[0].Body
		if plan := result.StatePlan(); plan != nil {
			result.Inputs = plan.Inputs
			result.Outputs = plan.Commit[0].After
		}
	}
	return &result
}

// Summaries are acyclic after folding bounded loops. A decision reads
// its condition and needs the union of both successors. Keep every field
// live at exits, copy preflights and iteration boundaries. Unknown effects
// (including stack and status operations) fence the scalar proof.
func (g *LeafGraph) pruneCallState() bool {
	changed := false
	liveIn := make([]ContinuationState, len(g.Nodes))
	done := make([]bool, len(g.Nodes))
	var visit func(int) ContinuationState
	visit = func(i int) ContinuationState {
		if i < 0 {
			return stateAll
		}
		if done[i] {
			return liveIn[i]
		}
		done[i], liveIn[i] = true, stateAll
		n := &g.Nodes[i]
		live := visit(n.Next)
		if n.Branch != nil {
			live |= visit(n.Taken) | changedField(n.Branch.Flag)
		}
		if n.Repeat != 0 {
			live = stateAll
		}
		for j := len(n.Body) - 1; j >= 0; j-- {
			rewrite, before := pruneScalar(n.Body[j], live, false)
			if rewrite.Changed {
				changed = true
				n.Body[j] = rewrite.Ops
			}
			live = before
		}
		body := n.Body[:0]
		for _, ins := range n.Body {
			if len(ins) != 0 {
				body = append(body, ins)
			}
		}
		n.Body = body
		if n.Copy == nil && n.Repeat == 0 {
			liveIn[i] = live
		}
		return liveIn[i]
	}
	visit(0)
	return changed
}

// CallOperands describes a typed native template. Position, rather than
// literal equality within one instance, determines the slot. Keep register
// identity, widths, instruction order and addressing modes in the body.
type CallOperands []uint32

func (a *CallOperands) Bind(v uint32, width int) Parameter {
	p := Parameter{Slot: len(*a), Width: width}
	*a = append(*a, v)
	return p
}

func (a *CallOperands) BindInstruction(ins []Op) []Op {
	out := CanonicalValues(ins)
	segment := func(s SegRef) SegRef {
		p := a.Bind(s.Offset, 4)
		s.AddressParameter = &p
		s.Offset = 0
		return s
	}
	for i, raw := range out {
		switch op := raw.(type) {
		case ConstI:
			out[i] = ReadParameter{Parameter: a.Bind(op.Value, op.Width), Out: op.Out}
		case Read:
			op.Seg = segment(op.Seg)
			out[i] = op
		case Write:
			op.Seg = segment(op.Seg)
			out[i] = op
		case IncMem:
			op.Seg = segment(op.Seg)
			out[i] = op
		}
	}
	return out
}

// Common columns are compile-time constants. Two slots may share one
// argument only if their unsigned difference is identical in every row.
type CallField struct {
	Index int // -1 for a constant
	Base  uint32
}

type CallColumns struct {
	Varying []int
	Fields  []CallField
}

func PlanCallColumns(rows []CallOperands) CallColumns {
	var out CallColumns
	if len(rows) == 0 {
		return out
	}
	for i, first := range rows[0] {
		f := CallField{Index: -1, Base: first}
		for _, row := range rows[1:] {
			if row[i] != first {
				f.Index = len(out.Varying)
				f.Base = 0
				break
			}
		}
		if f.Index >= 0 {
		candidate:
			for k, j := range out.Varying {
				delta := first - rows[0][j]
				for _, row := range rows[1:] {
					if row[i]-row[j] != delta {
						continue candidate
					}
				}
				f.Index, f.Base = k, delta
				break
			}
			if f.Index == len(out.Varying) {
				out.Varying = append(out.Varying, i)
			}
		}
		out.Fields = append(out.Fields, f)
	}
	return out
}
