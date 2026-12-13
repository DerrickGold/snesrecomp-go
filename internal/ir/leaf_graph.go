package ir

// Nodes are in stable source order with the entry first. Successful paths
// return through a plain RTS/RTL. A declined path re-enters the ordinary
// call with the original caller state and has no committed guest effects.
const (
	LeafReturn    = -1
	LeafFallback  = -2
	maxLeafBlocks = 8
	maxLeafSteps  = 20
	maxLeafPaths  = 64
	maxLeafGuards = 3
)

type LeafNode struct {
	FrameBytes, StackIn int // ancestor return bytes and saved register bytes
	Repeat              int // statically bounded self-loop, zero for ordinary nodes
	Copy                *TerminatedCopy
	Push                *ReturnImage // at the end of the body, before the nested entry
	PC                  uint32
	Body                [][]Op
	Branch              *CondBranch
	Next, Taken         int
}

type LeafGraph struct {
	CopyGuard, Status, RegisterStack bool
	ExtraBytes, Depth, Calls         int
	Nodes                            []LeafNode
	Partial                          bool
	Paths                            int
}

// SummarizeCalls first tries every reachable block together. When only a
// subset can run, consider the local predecessors of each plain return.
// Site selection uses no execution counts. Ties keep the first return.
func (f RoutineFlow) SummarizeCalls(partial bool) *LeafSummary {
	if f.callProofs {
		if s := f.terminatedCopy(); s != nil {
			return s
		}
		// Status and register saves need staged state even in a single block.
		if len(f.Blocks) == 1 && f.needsStaging() {
			return f.summarizeGraph(nil)
		}
	}
	if len(f.Blocks) <= 1 {
		return f.SummarizeLeaf()
	}
	if f.Entry < 0 || f.Entry >= len(f.Blocks) {
		return nil
	}
	if len(f.Blocks) <= maxLeafBlocks {
		if s := f.summarizeGraph(nil); s != nil {
			return s
		}
	}
	if !partial {
		return nil
	}
	prev := make([][]int, len(f.Blocks))
	for i, b := range f.Blocks {
		for _, e := range b.Exit.Edges {
			if e.Target >= 0 && e.Target < len(prev) {
				prev[e.Target] = append(prev[e.Target], i)
			}
		}
	}
	var best *LeafSummary
	for end, b := range f.Blocks {
		if b.Exit.Return == nil || b.Exit.Opaque || b.Exit.Frame != CallerFrame {
			continue
		}
		keep := map[int]bool{end: true}
		queue := []int{end}
		for len(queue) > 0 && len(keep) <= maxLeafBlocks {
			n := queue[0]
			queue = queue[1:]
			for _, p := range prev[n] {
				if !keep[p] {
					keep[p] = true
					queue = append(queue, p)
				}
			}
		}
		if len(keep) > maxLeafBlocks || !keep[f.Entry] || len(keep) == len(f.Blocks) {
			continue
		}
		s := f.summarizeGraph(keep)
		if s != nil && (best == nil || s.Graph.Paths > best.Graph.Paths ||
			s.Graph.Paths == best.Graph.Paths && s.Memory.Body < best.Memory.Body) {
			best = s
		}
	}
	return best
}

func (f RoutineFlow) summarizeGraph(keep map[int]bool) *LeafSummary {
	entry := f.Blocks[f.Entry]
	if entry.M > 1 || entry.X > 1 {
		return nil
	}
	ids := []int{f.Entry}
	for i := range f.Blocks {
		if i != f.Entry && (keep == nil || keep[i]) {
			ids = append(ids, i)
		}
	}
	index := make(map[int]int, len(ids))
	for ix, id := range ids {
		index[id] = ix
	}
	g := &LeafGraph{Nodes: make([]LeafNode, len(ids))}
	s := &LeafSummary{M: entry.M, X: entry.X, Graph: g}
	returns := 0
	for i, id := range ids {
		b := f.Blocks[id]
		e := b.Exit
		if !f.callProofs && (b.M != entry.M || b.X != entry.X) || e.Opaque || e.Call != nil || len(b.Instructions) == 0 {
			return nil
		}
		n := &g.Nodes[i]
		n.PC = b.PC
		n.Body = b.Instructions
		last := n.Body[len(n.Body)-1]
		if len(last) == 0 {
			return nil
		}
		for j, edge := range e.Edges {
			if edge.Target < 0 || edge.Target >= len(f.Blocks) || j > 1 {
				return nil
			}
			target := f.Blocks[edge.Target]
			if target.PC != edge.PC || target.M != edge.M || target.X != edge.X {
				return nil
			}
			next, ok := index[edge.Target]
			if !ok {
				next = LeafFallback
				g.Partial = true
			}
			if j == 0 {
				n.Next = next
			} else {
				n.Taken = next
			}
		}
		switch tail := last[0].(type) {
		case Return:
			if len(last) != 1 || e.Return == nil || tail != *e.Return || tail.Interrupt || tail.OwnFrameWord ||
				e.Frame != CallerFrame || len(e.Edges) != 0 || (returns > 0 && tail.Long != s.Long) {
				return nil
			}
			s.Long = tail.Long
			returns++
			n.Next = LeafReturn
		case CondBranch:
			if len(last) != 1 || !decisionFlag(tail.Flag) || (tail.TakeIf != 0 && tail.TakeIf != 1) ||
				len(e.Edges) != 2 || e.Edges[0].Kind != FlowNext || e.Edges[1].Kind != FlowTaken {
				return nil
			}
			n.Branch = &tail
			if f.callProofs && e.Edges[1].Target == id {
				if trips := f.fixedTripCount(id); trips > 0 {
					n.Repeat = trips
					n.Branch = nil
				}
			}
		case Goto:
			if len(last) != 1 || len(e.Edges) != 1 || e.Edges[0].Kind != FlowJump {
				return nil
			}
		default:
			if len(e.Edges) != 1 || e.Edges[0].Kind != FlowNext {
				return nil
			}
		}
		if n.Next != LeafReturn && (e.Frame != NoFrame || e.Return != nil) {
			return nil
		}
		if n.Next == LeafReturn || n.Branch != nil || n.Repeat != 0 || e.Edges[0].Kind == FlowJump {
			n.Body = n.Body[:len(n.Body)-1]
		}
		s.Memory.Body += len(n.Body)
		if s.Memory.Body > maxLeafSteps {
			return nil
		}
	}
	if returns == 0 || !f.proveLeafPaths(s) {
		return nil
	}
	return s
}

// Walk each path from the original entry facts. The same block reached via
// two sides of a diamond may require two different bounds on X or Y. Merge
// the predicates, never the index deltas. A fallback cannot undo a store.
func (f RoutineFlow) proveLeafPaths(s *LeafSummary) bool {
	g := s.Graph
	if f.callProofs && !g.planCallStack() {
		return false
	}
	var seen, active [maxLeafBlocks]bool
	var path [maxLeafBlocks]int
	var walk func(int, int) bool
	walk = func(i, depth int) bool {
		if i >= 0 {
			if active[i] {
				return false
			}
			seen[i], active[i] = true, true
			path[depth] = i
			n := g.Nodes[i]
			ok := walk(n.Next, depth+1) && (n.Branch == nil || walk(n.Taken, depth+1))
			active[i] = false
			return ok
		}
		cursor := wramCursor{indexMode: s.X}
		var p LeafSummary
		for _, id := range path[:depth] {
			n := g.Nodes[id]
			if n.Copy != nil {
				// The slow path can restore pushes, never arbitrary stores.
				if p.Memory.Writes != 0 || n.Repeat != 0 {
					return false
				}
				g.CopyGuard = true
				p.Memory.Reads++
				p.Memory.Writes++
				p.Inputs |= (ChangedX | ChangedY) &^ p.Outputs
				p.Outputs |= ChangedX | ChangedY
				cursor.forgetIndices()
			}
			if n.Repeat < 0 || n.Repeat > maxSummaryTrips {
				return false
			}
			if !f.appendLeafBody(&p, &cursor, n.Body) {
				return false
			}
			// Check the addresses in every iteration, but charge emitted
			// code size only once. The body stays a counted loop in C.
			reads, writes, steps := p.Memory.Reads, p.Memory.Writes, p.Memory.Steps
			for trip := 1; trip < n.Repeat; trip++ {
				if !f.appendLeafBody(&p, &cursor, n.Body) {
					return false
				}
				p.Memory.Reads, p.Memory.Writes, p.Memory.Steps = reads, writes, steps
			}
			if n.Branch != nil {
				p.Inputs |= changedField(n.Branch.Flag) &^ p.Outputs
			}
		}
		if i == LeafFallback {
			if p.Memory.Writes != 0 {
				return false
			}
		} else {
			g.Paths++
			if g.Paths > maxLeafPaths {
				return false
			}
			s.Outputs |= p.Outputs
		}
		g.Status = g.Status || p.status
		s.Inputs |= p.Inputs
		m := &s.Memory
		m.Binary = m.Binary || p.Memory.Binary
		m.CheckDB = m.CheckDB || p.Memory.CheckDB
		m.FullBank = m.FullBank || p.Memory.FullBank
		m.Reads = max(m.Reads, p.Memory.Reads)
		m.Writes = max(m.Writes, p.Memory.Writes)
		m.Steps = max(m.Steps, p.Memory.Steps)
		for _, guard := range p.Memory.Guards {
			m.Guards = mergeWRAMGuard(m.Guards, guard)
		}
		return len(m.Guards) <= maxLeafGuards
	}
	if !walk(0, 0) || g.Paths == 0 {
		return false
	}
	for _, visited := range seen[:len(g.Nodes)] {
		if !visited {
			return false
		}
	}
	return true
}
