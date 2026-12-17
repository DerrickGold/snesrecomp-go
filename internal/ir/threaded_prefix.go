package ir

// ThreadedPrefix is a speculative, acyclic copy of a handler's entry graph.
// Members[i] names the original block where Nodes[i] must restart on a
// failed local check. Negative Next values encode -(slot+1) in Exits, whose
// entries are also original block indices. No original landing is removed.
type ThreadedPrefix struct {
	Nodes          []CallbackNode
	Members, Exits []int
	Binary         bool
}

// ThreadedPrefix follows only local, same-width transfers. A terminal block
// belongs entirely to the ordinary emitter, including any work before its
// transfer. A back edge is an exit, while a completed join can be shared.
func (f RoutineFlow) ThreadedPrefix() *ThreadedPrefix {
	if f.callProofs || f.Entry < 0 || f.Entry >= len(f.Blocks) {
		return nil
	}
	const maxNodes, maxInstructions = 10, 48
	p := new(ThreadedPrefix)
	exit := func(id int) int {
		for i, v := range p.Exits {
			if v == id {
				return -1 - i
			}
		}
		p.Exits = append(p.Exits, id)
		return -len(p.Exits)
	}
	point := map[int]int{}
	pending := map[int]bool{}
	steps := 0
	branch, memory := false, false
	var visit func(int) int
	visit = func(id int) int {
		if pending[id] {
			return exit(id)
		}
		if j, ok := point[id]; ok {
			return j
		}
		b := f.Blocks[id]
		if len(p.Nodes) == maxNodes || steps+len(b.Instructions) > maxInstructions ||
			b.PC>>16 != f.Blocks[f.Entry].PC>>16 {
			return exit(id)
		}
		n, ok := f.threadedPrefixNode(id)
		if !ok {
			return exit(id)
		}
		j := len(p.Nodes)
		point[id], pending[id] = j, true
		steps += len(b.Instructions)
		p.Binary = p.Binary || n.Memory.Binary
		branch = branch || n.Branch != nil
		memory = memory || n.Memory.Reads+n.Memory.Writes > 0
		p.Members = append(p.Members, id)
		p.Nodes = append(p.Nodes, CallbackNode{})
		for _, e := range b.Exit.Edges {
			n.Next = append(n.Next, visit(e.Target))
		}
		p.Nodes[j] = n
		delete(pending, id)
		return j
	}
	if visit(f.Entry) != 0 || len(p.Nodes) < 2 || !branch || !memory {
		return nil
	}
	return p
}

func (f RoutineFlow) threadedPrefixNode(id int) (CallbackNode, bool) {
	b := f.Blocks[id]
	count, ok := f.PackedBody(id)
	if !ok || b.Exit.Indexed != nil || count == 0 || len(b.Instructions) > 20 {
		return CallbackNode{}, false
	}
	n := CallbackNode{PC: b.PC, Body: b.Instructions[:count:count]}
	if len(b.Exit.Edges) == 2 {
		br := b.Instructions[count][0].(CondBranch)
		n.Branch = &br
	}
	// Prefer entry-relative guards, including induction steps and indivisible
	// read-modify-writes. Once a store commits there must be no possible
	// rejection in the rest of this node.
	if m, ok := f.wramBlock(id); ok {
		n.Memory, n.Preflight = m, true
		return n, true
	}
	var reads int
	var store, binary bool
	for _, ops := range n.Body {
		r, ok := f.scalarInstruction(ops, true)
		if !ok {
			return CallbackNode{}, false
		}
		reads += r
		for _, raw := range ops {
			switch op := raw.(type) {
			case Write:
				store = true
			case IncMem:
				return CallbackNode{}, false
			case Alu:
				binary = binary || op.Kind == Add || op.Kind == Sub
			}
		}
	}
	// A transfer can still express an index in terms of an entry register.
	// A data-dependent index requires per-read checks and a local rollback,
	// which is safe only if this node has no writes.
	n.Memory, n.Preflight = callbackBounds(n.Body, b.M, b.X)
	if store && !n.Preflight {
		return CallbackNode{}, false
	}
	n.Memory.Body, n.Memory.Reads, n.Memory.Binary = count, reads, binary
	return n, true
}
