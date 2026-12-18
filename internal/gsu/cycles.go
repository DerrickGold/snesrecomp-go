package gsu

type graphEdge struct{ from, to uint32 }

// onCycle finds the nodes on a cycle of a directed graph (Tarjan).
func onCycle(pcs []uint32, edges []graphEdge) map[uint32]bool {
	next := make(map[uint32][]uint32)
	for _, e := range edges {
		next[e.from] = append(next[e.from], e.to)
	}
	index := make(map[uint32]int)
	low := make(map[uint32]int)
	onStack := make(map[uint32]bool)
	var stack []uint32
	cyclic := make(map[uint32]bool)
	var visit func(uint32)
	visit = func(v uint32) {
		index[v] = len(index) + 1
		low[v] = index[v]
		stack = append(stack, v)
		onStack[v] = true
		for _, w := range next[v] {
			if index[w] == 0 {
				visit(w)
				low[v] = min(low[v], low[w])
			} else if onStack[w] {
				low[v] = min(low[v], index[w])
			}
			if w == v {
				cyclic[v] = true
			}
		}
		if low[v] != index[v] {
			return
		}
		top := len(stack) - 1
		for stack[top] != v {
			top--
		}
		if len(stack)-top > 1 {
			for _, w := range stack[top:] {
				cyclic[w] = true
			}
		}
		for _, w := range stack[top:] {
			onStack[w] = false
		}
		stack = stack[:top]
	}
	for _, pc := range pcs {
		if index[pc] == 0 {
			visit(pc)
		}
	}
	return cyclic
}
