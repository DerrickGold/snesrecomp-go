package regions

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/graph"
)

// Region has local Members and nested Calls. An invocation pushes its own
// Resume, visits the referenced fragment, then pops ONLY at its Returns.
// Never connect a shared return to the union of its callers' continuations.
type Region struct {
	Members []int
	Calls   []Invoke `json:",omitempty"`
	Exits   []Exit   `json:",omitempty"`
}

type Invoke struct {
	At, Fragment, Resume int
}

type Exit struct {
	At, To int
	Reason string
}

// Fragment is the part of a callee on paths to a particular return contract.
// An unmatched branch is retained as an exit, even in a partially covered child.
type Fragment struct {
	Region
	Entry   int
	Returns []int
}

// Cut is the first unsupported arm encountered. A surviving sibling can
// still close the loop, so this is independent of the final result.
type LoopCheck struct {
	// MemoryMiss is the first failed local memory-loop check. A loop
	// may still be covered by another plan or optimized in part.
	MemoryBlock  uint32          `json:",omitempty"` // start of the rejected block, when available
	MemoryOps    []string        `json:",omitempty"` // operations of the first unsupported instruction
	Secondary    *CursorCheck    `json:",omitempty"`
	MemoryAccess *RejectedAccess `json:",omitempty"`
	MemoryMiss   string          `json:",omitempty"`
	Result       string
	Cut          string `json:",omitempty"`
	CutPC        uint32 `json:",omitempty"`
}

type Loop struct {
	Check *LoopCheck `json:",omitempty"`
	Region
	Entries []int
	// Guards are conditional rejoins after unknown indexed calls. They are
	// never used as evidence when deriving a callee's return contract.
	Guards []Invoke `json:",omitempty"`
	// Expanded counts each block once, even with several call paths.
	// Instruction counts use the guest PCs preserved before fusion.
	ExpandedBlocks, ExpandedInstructions, IndexedTailSites int
}

// localEdges follows a call atomically for the purpose of loop discovery.
// The corresponding Invoke keeps the entire intervening IR for consumers.
func (n *Node) localEdges(guards bool, visit func(int)) {
	for _, to := range n.Next {
		visit(to)
	}
	if n.Site != nil {
		for _, r := range n.Site.Resumes {
			if r.Fragment >= 0 || guards && r.Guarded {
				visit(r.To)
			}
		}
	}
}

func (g *Graph) fragment(k fragmentKey, facts []returns) Fragment {
	f := Fragment{Entry: k.entry}
	seen := map[int]bool{k.entry: true}
	f.Members = []int{k.entry}
	for head := 0; head < len(f.Members); head++ {
		id := f.Members[head]
		n := &g.Nodes[id]
		if n.Return != "" {
			f.Returns = append(f.Returns, id)
		}
		n.localEdges(false, func(to int) {
			if !seen[to] && facts[to]&k.want != 0 {
				seen[to] = true
				f.Members = append(f.Members, to)
			}
		})
	}
	slices.Sort(f.Members)
	slices.Sort(f.Returns)
	g.bind(&f.Region, seen, nil)
	return f
}

func (g *Graph) bind(r *Region, inside map[int]bool, guards *[]Invoke) {
	for _, id := range r.Members {
		n := &g.Nodes[id]
		for _, to := range n.Next {
			if !inside[to] {
				r.Exits = append(r.Exits, Exit{id, to, "branch"})
			}
		}
		// The node retains all destinations for computed and nonlocal edges.
		if n.Tail {
			r.Exits = append(r.Exits, Exit{id, -1, n.Boundary})
		} else if len(n.External) > 0 {
			r.Exits = append(r.Exits, Exit{id, -1, "external"})
		}
		if n.Site == nil {
			continue
		}
		for _, res := range n.Site.Resumes {
			call := Invoke{id, res.Fragment, res.To}
			switch {
			case res.Fragment < 0:
				if guards != nil && res.Guarded && inside[res.To] {
					*guards = append(*guards, call)
				}
				r.Exits = append(r.Exits, Exit{id, res.To, res.Reason})
			case inside[res.To]:
				r.Calls = append(r.Calls, call)
			default:
				r.Exits = append(r.Exits, Exit{id, res.To, "call_exit"})
			}
		}
	}
}

// Expanded visits each decoder block in a loop and its callees once, even
// for shared children or recursion. Calls retain their distinct contexts.
func (g *Graph) Expanded(loop Loop) []int {
	ids := slices.Clone(loop.Members)
	visited := make(map[int]bool)
	pending := slices.Clone(loop.Calls)
	for len(pending) > 0 {
		i := pending[len(pending)-1].Fragment
		pending = pending[:len(pending)-1]
		if visited[i] {
			continue
		}
		visited[i] = true
		f := &g.Fragments[i]
		ids = append(ids, f.Members...)
		pending = append(pending, f.Calls...)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// Discover balanced cycles first, then conditional ones. Removing the entry
// blocks of a component exposes its nested cycles. Multiple entries are
// retained for irreducible control flow.
func (g *Graph) loops() {
	for _, guarded := range []bool{false, true} {
		if guarded && g.Stats.Guarded == 0 {
			break
		}
		succ := make([][]int, len(g.Nodes))
		pred := make([][]int, len(g.Nodes))
		for i := range g.Nodes {
			g.Nodes[i].localEdges(guarded, func(to int) {
				succ[i] = append(succ[i], to)
				pred[to] = append(pred[to], i)
			})
		}
		for _, members := range graph.Components(succ) {
			g.component(members, succ, pred, guarded)
		}
	}
	g.Stats.Loops = len(g.Loops)
}

func (g *Graph) component(members []int, succ, pred [][]int, guarded bool) {
	if len(members) == 1 && !slices.Contains(succ[members[0]], members[0]) {
		return
	}
	slices.Sort(members)
	in := make(map[int]bool, len(members))
	for _, id := range members {
		in[id] = true
	}
	l := Loop{Region: Region{Members: members}}
	var inner []int
	index := make(map[int]int)
	for _, id := range members {
		entry := g.Nodes[id].Owner == id
		for _, p := range pred[id] {
			entry = entry || !in[p]
		}
		if entry {
			l.Entries = append(l.Entries, id)
		} else {
			index[id] = len(inner)
			inner = append(inner, id)
		}
	}
	if guarded {
		g.bind(&l.Region, in, &l.Guards)
	} else {
		g.bind(&l.Region, in, nil)
	}
	if !guarded || len(l.Guards) > 0 {
		expanded := g.Expanded(l)
		l.ExpandedBlocks = len(expanded)
		for _, id := range expanded {
			l.ExpandedInstructions += len(g.Nodes[id].PCs)
			if g.Nodes[id].Tail {
				l.IndexedTailSites++
			}
		}
		g.Loops = append(g.Loops, l)
		if len(l.Calls) > 0 {
			g.Stats.CallingLoops++
		}
		if len(l.Guards) > 0 {
			g.Stats.GuardedLoops++
		}
	}
	if len(inner) == 0 || len(l.Entries) == 0 {
		return
	}
	edges := make([][]int, len(inner))
	for i, id := range inner {
		for _, to := range succ[id] {
			if j, ok := index[to]; ok {
				edges[i] = append(edges[i], j)
			}
		}
	}
	for _, sub := range graph.Components(edges) {
		for i, j := range sub {
			sub[i] = inner[j]
		}
		g.component(sub, succ, pred, guarded)
	}
}
