package ir

// ReturnImage describes the pushes below the outer caller's return word.
// KnownPB is set only after a long call has established an inner code bank.
type ReturnImage struct {
	Word          uint16
	Long, KnownPB bool
	PB            uint8
	Offset        int
}

func (r ReturnImage) End() int {
	if r.Long {
		return r.Offset + 3
	}
	return r.Offset + 2
}

func (f RoutineFlow) NestedCandidate() bool {
	if len(f.Blocks) > 4*maxLeafBlocks || f.Entry < 0 || f.Entry >= len(f.Blocks) {
		return false
	}
	entry := f.Blocks[f.Entry]
	has := false
	n := 0
	for _, b := range f.Blocks {
		if !f.callProofs && (b.M != entry.M || b.X != entry.X) {
			continue
		}
		n++
		if b.Exit.Opaque || n > maxLeafBlocks {
			return false
		}
		if b.Exit.Call != nil {
			has = true
		}
	}
	return has
}

// ComposeNested contracts only exact, closed, balanced calls. Build an
// ordinary graph for the parent first, splice in each complete child, and
// repeat the proofs on the resulting paths. Combining independent bounds
// would be unsound when a child changes an index used after the return.
func (f RoutineFlow) ComposeNested(lookup func(uint32, uint8, uint8) *LeafSummary) *LeafSummary {
	s, _ := f.AnalyzeNested(lookup)
	return s
}

// AnalyzeNested shares the proof used for production emission.
func (f RoutineFlow) AnalyzeNested(lookup func(uint32, uint8, uint8) *LeafSummary) (*LeafSummary, NestedFailure) {
	if !f.NestedCandidate() {
		return rejected("ineligible")
	}
	type splice struct {
		pos   int
		op    Call
		child *LeafSummary
	}
	var calls []splice
	f.Blocks = append([]FlowBlock(nil), f.Blocks...)
	entry := f.Blocks[f.Entry]
	keep := map[int]bool{f.Entry: true}
	for i := range f.Blocks {
		b := &f.Blocks[i]
		if !f.callProofs && (b.M != entry.M || b.X != entry.X) {
			continue
		}
		pos := 0
		if i != f.Entry {
			pos = len(keep)
			keep[i] = true
		}
		e := b.Exit
		if e.Call == nil {
			continue
		}
		n := len(b.Instructions)
		if n == 0 || len(b.Instructions[n-1]) != 1 || e.Frame != CalleeFrame || e.Return != nil || len(e.Edges) == 0 || len(e.Edges) > 4 {
			return rejected("call-shape")
		}
		op, ok := b.Instructions[n-1][0].(Call)
		if !ok || op != *e.Call || op.Indirect || op.TableBase != nil || op.SourcePC == nil || op.Target == nil {
			return rejected("call-target")
		}
		m, x := b.M, b.X
		if f.callProofs {
			m, x = exitWidths(*b)
		}
		if op.EntryM != m || op.EntryX != x {
			return rejected("call-width")
		}
		length := uint32(3)
		if op.Long {
			length++
		}
		pc := *op.SourcePC
		if pc>>16 != b.PC>>16 || (!op.Long && *op.Target>>16 != pc>>16) {
			return rejected("call-bank")
		}
		s := lookup(*op.Target, m, x)
		if s == nil {
			return nil, NestedFailure{Reason: "missing-child", Child: e.Call}
		}
		if s.Long != op.Long || s.M != m || s.X != x {
			return rejected("child-frame-or-width")
		}
		if s.Graph != nil && (s.Graph.Partial || len(s.Graph.Nodes) == 0) {
			return rejected("partial-child")
		}
		// Only a complete scalar child proves that both widths survive.
		// A decoder may have retained other M/X continuations for this
		// same return PC. No other transfer may leave the kept graph.
		var edge FlowEdge
		seen := map[[2]uint8]bool{}
		for j, a := range e.Edges {
			width := [2]uint8{a.M, a.X}
			if a.PC != pc&0xff0000|uint32(uint16(pc+length)) || a.M > 1 || a.X > 1 || seen[width] ||
				j == 0 && a.Kind != FlowResume || j != 0 && a.Kind != FlowDispatch {
				return rejected("resume-ambiguous")
			}
			seen[width] = true
			if a.M == m && a.X == x {
				edge = a
			}
		}
		if !seen[[2]uint8{m, x}] || edge.Target < 0 || edge.Target >= len(f.Blocks) {
			return rejected("resume-missing")
		}
		calls = append(calls, splice{pos, op, s})
		b.Instructions = append(b.Instructions[:n-1:n-1], []Op{Goto{}})
		edge.Kind = FlowJump
		b.Exit = FlowExit{Edges: []FlowEdge{edge}}
	}
	parent := f.summarizeGraph(keep)
	if parent == nil || parent.Graph.Partial {
		return rejected("parent-graph")
	}
	g := parent.Graph
	for _, c := range calls {
		first := len(g.Nodes)
		next := g.Nodes[c.pos].Next
		child := []LeafNode{{Body: c.child.Body, Next: LeafReturn}}
		depth := 1
		if inner := c.child.Graph; inner != nil {
			child = inner.Nodes
			depth += inner.Depth
		}
		if first+len(child) > maxLeafBlocks {
			return rejected("combined-block-budget")
		}
		push := ReturnImage{Long: c.op.Long}
		push.Word = uint16(*c.op.SourcePC + uint32(push.End()))
		g.Nodes[c.pos].Next = first
		g.Nodes[c.pos].Push = &push
		g.Depth = max(g.Depth, depth)
		g.Calls++
		g.ExtraBytes = max(g.ExtraBytes, push.End())
		for _, v := range child {
			if f.callProofs {
				v.FrameBytes += push.End()
			}
			if v.Push != nil {
				inner := *v.Push
				inner.Offset += push.End()
				if !inner.KnownPB && c.op.Long {
					inner.KnownPB = true
					inner.PB = uint8(*c.op.Target >> 16)
				}
				v.Push = &inner
				g.ExtraBytes = max(g.ExtraBytes, inner.End())
				g.Calls++
			}
			if v.Next == LeafReturn {
				v.Next = next
			} else {
				v.Next += first
			}
			if v.Branch != nil {
				v.Taken += first
			}
			g.Nodes = append(g.Nodes, v)
		}
	}
	out := &LeafSummary{Graph: g, M: parent.M, X: parent.X, Long: parent.Long}
	for _, v := range g.Nodes {
		out.Memory.Body += len(v.Body)
	}
	g.Paths = 0
	if out.Memory.Body > maxLeafSteps {
		return rejected("combined-step-budget")
	}
	if !f.proveLeafPaths(out) {
		return rejected("combined-path")
	}
	return out, NestedFailure{}
}
