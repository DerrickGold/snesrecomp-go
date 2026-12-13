package ir

// PackedPath is a closed set of same-width local blocks with one public
// entry and one continuation. Interior labels cannot have outside callers.
type PackedPath struct {
	Nodes []int
	Exit  int
}

// PackedBody excludes the local transfer itself. The backend must still
// certify each payload and recheck the emitted transfers for extra hooks.
func (f RoutineFlow) PackedBody(i int) (int, bool) {
	b := f.Blocks[i]
	n := len(b.Instructions)
	e := b.Exit
	if n == 0 || b.M > 1 || b.X > 1 || e.Opaque || e.Frame != NoFrame || e.Call != nil || e.Return != nil || len(e.Edges) < 1 || len(e.Edges) > 2 {
		return 0, false
	}
	for _, a := range e.Edges {
		if a.Target < 0 || a.Target >= len(f.Blocks) || a.M != b.M || a.X != b.X {
			return 0, false
		}
		dst := f.Blocks[a.Target]
		if dst.PC != a.PC || dst.M != a.M || dst.X != a.X {
			return 0, false
		}
	}
	last := b.Instructions[n-1]
	if len(e.Edges) == 2 {
		if len(last) != 1 || e.Edges[0].Kind != FlowNext || e.Edges[1].Kind != FlowTaken {
			return 0, false
		}
		br, ok := last[0].(CondBranch)
		return n - 1, ok && decisionFlag(br.Flag) && (br.TakeIf == 0 || br.TakeIf == 1)
	}
	if e.Edges[0].Kind == FlowJump && len(last) == 1 {
		_, ok := last[0].(Goto)
		return n - 1, ok
	}
	return n, e.Edges[0].Kind == FlowNext
}

// PackedPaths grows short regions along the fall-through edge first.
// Keep the last prefix with one exit. A loop may reenter the root, but a
// cycle with no native exit is never selected. The limits also bound the
// signed displacement and the work needed to examine a large routine.
func (f RoutineFlow) PackedPaths(eligible, protected []bool) []PackedPath {
	n := len(f.Blocks)
	if len(eligible) != n || len(protected) != n {
		return nil
	}
	protected = append([]bool(nil), protected...)
	pred := make([][]int, n)
	usable := make([]bool, n)
	for i, b := range f.Blocks {
		if eligible[i] {
			_, usable[i] = f.PackedBody(i)
		}
		for _, e := range b.Exit.Edges {
			if e.Target >= 0 && e.Target < n {
				pred[e.Target] = append(pred[e.Target], i)
			}
		}
	}
	var paths []PackedPath
	for root := range f.Blocks {
		if !usable[root] {
			continue
		}
		inside := map[int]bool{}
		var nodes []int
		best := PackedPath{}
		work := 0
		for next := root; next >= 0 && len(nodes) < 12; {
			work += len(f.Blocks[next].Instructions)
			if work > 96 {
				break
			}
			inside[next] = true
			nodes = append(nodes, next)
			next = -1
			exit := -1
			for _, id := range nodes {
				for _, e := range f.Blocks[id].Exit.Edges {
					t := e.Target
					if inside[t] {
						continue
					}
					if exit == -1 {
						exit = t
					} else if exit != t {
						exit = -2
					}
					if next >= 0 || !usable[t] || protected[t] || t == f.Entry {
						continue
					}
					private := true
					for _, p := range pred[t] {
						if !inside[p] && p != t {
							private = false
							break
						}
					}
					if private {
						next = t
					}
				}
			}
			if exit >= 0 && (len(nodes) > 1 || (len(f.Blocks[root].Exit.Edges) == 2 &&
				(f.Blocks[root].Exit.Edges[0].Target == root || f.Blocks[root].Exit.Edges[1].Target == root))) {
				best = PackedPath{nodes[:len(nodes):len(nodes)], exit}
			}
		}
		if len(best.Nodes) > 0 {
			for _, i := range best.Nodes {
				usable[i] = false
			}
			// The new edge can enter this node, even if an old predecessor
			// will be dropped. Keep its label externally available.
			protected[best.Exit] = true
			paths = append(paths, best)
		}
	}
	return paths
}
