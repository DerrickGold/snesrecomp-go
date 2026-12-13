package ir

// PrivateLinks maps each emitted root to its sole private continuation.
// Count incoming edges after contracting successful packed paths. Arbitrary
// incoming edges (including calls and width dispatches) still own labels.
// A continuation's *outgoing* transfer may remain native and have many exits.
func (f RoutineFlow) PrivateLinks(paths []PackedPath, protected []bool) map[int]int {
	n := len(f.Blocks)
	if len(protected) != n || f.Entry < 0 || f.Entry >= n {
		return nil
	}
	owner := make([]int, n)
	pred := make([]int, n)
	next := map[int]int{}
	for i := range owner {
		owner[i] = i
		pred[i] = -1
	}
	for _, path := range paths {
		if len(path.Nodes) == 0 || path.Exit < 0 || path.Exit >= n {
			return nil
		}
		root := path.Nodes[0]
		for _, i := range path.Nodes {
			if i < 0 || i >= n || owner[i] != i {
				return nil
			}
			owner[i] = root
		}
		next[root] = path.Exit
	}
	for from, b := range f.Blocks {
		for _, edge := range b.Exit.Edges {
			to := edge.Target
			if to < 0 || to >= n {
				continue
			}
			if owner[from] == owner[to] {
				if _, path := next[from]; from == to && !path {
					pred[to] = -2
				}
				continue
			}
			if pred[to] == -1 {
				pred[to] = owner[from]
			} else if pred[to] != owner[from] {
				pred[to] = -2
			}
		}
		if owner[from] != from || len(b.Exit.Edges) != 1 {
			continue
		}
		if _, path := next[from]; !path {
			if count, ok := f.PackedBody(from); ok && count > 0 {
				next[from] = b.Exit.Edges[0].Target
			}
		}
	}
	for i, j := range next {
		a, b := f.Blocks[i], f.Blocks[j]
		if pred[j] != i || j == f.Entry || owner[j] != j || protected[j] || b.Exit.Opaque || a.M != b.M || a.X != b.X {
			delete(next, i)
		}
	}
	return next
}
