package regions

import (
	pricing "github.com/DerrickGold/snesrecomp-go/internal/ir/cost"
	"math/bits"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// StateExit is a real label in the original owner. Dirty is the union
// of definitions visible on arrivals at this exit, before converting the
// packed flag bits into a single status byte.
type StateExit struct {
	Node  int
	Key   ir.HandlerKey
	Dirty ir.ContinuationState
}

// Local segments stop before any unsupported block. A taken side exit
// publishes the surviving fields and enters that exact original label.
// A failed speculative memory access still restarts the current iteration.
// This separates ordinary continuation edges from speculative failures.
type segment struct {
	g       *Graph
	plan    *StatePlan
	claimed []bool
	ids     map[int]int
	active  map[int]bool
	insns   int
	repeat  bool
}

func (s *segment) exit(id int) int {
	for i, to := range s.plan.Exits {
		if to.Node == id {
			return Leave - i
		}
	}
	n := s.g.Nodes[id]
	s.plan.Exits = append(s.plan.Exits, StateExit{Node: id, Key: n.Start})
	return Leave - len(s.plan.Exits) + 1
}

// Only local, stack-neutral steps are eligible here. The call expander
// owns guest stack images and any cross-procedure execution.
func (n *Node) localStep(id int, memory bool) (StateNode, int, bool) {
	return n.localStateStep(id, memory, false)
}

func (n *Node) localStateStep(id int, memory, extended bool) (StateNode, int, bool) {
	b := StateNode{Node: id, PC: n.Start.Address, Last: n.Last.Address, Taken: Retry}
	if n.StateBarrier || n.Boundary != "" || !memory && (n.PStack != 0 || n.PDepth != 0) ||
		n.Site != nil || n.Return != "" || n.Tail || n.Exit.Opaque || len(n.External) != 0 ||
		len(n.Body) == 0 || len(n.Exit.Edges) != len(n.Next) || n.Start.M != n.Last.M || n.Start.X != n.Last.X {
		return b, 0, false
	}
	body := n.Body
	last := body[len(body)-1]
	switch len(n.Next) {
	case 1:
		switch n.Exit.Edges[0].Kind {
		case ir.FlowJump:
			if len(last) != 1 {
				return b, 0, false
			}
			if _, ok := last[0].(ir.Goto); !ok {
				return b, 0, false
			}
			body = body[:len(body)-1]
		case ir.FlowNext:
		default:
			return b, 0, false
		}
	case 2:
		if len(last) != 1 || n.Exit.Edges[0].Kind != ir.FlowNext || n.Exit.Edges[1].Kind != ir.FlowTaken {
			return b, 0, false
		}
		op, ok := last[0].(ir.CondBranch)
		if !ok {
			return b, 0, false
		}
		if _, ok := ir.RegionFlagUse(op); !ok {
			return b, 0, false
		}
		b.Branch = &op
		body = body[:len(body)-1]
	default:
		return b, 0, false
	}
	b.Body = body
	stores := 0
	m := n.Start.M
	for _, ops := range body {
		checker := ir.RegionInstruction
		if memory {
			checker = ir.MemoryInstruction
		}
		e, ok := checker(ops, m, n.Start.X)
		if !ok || !extended && (e.Stack.Width != 0 || e.NextM != n.Start.M) {
			return b, 0, false
		}
		b.effects = append(b.effects, e)
		b.Widths = append(b.Widths, m)
		m = e.NextM
		stores += e.Stores
	}
	if m != n.Start.M {
		return b, 0, false
	}
	return b, stores, true
}

func (s *segment) visit(id int) int {
	p := s.plan
	if index, ok := s.ids[id]; ok {
		if index == 0 {
			s.repeat = true
			return 0
		}
		// Re-enter inner loops through the ordinary header, never by
		// starting an unbounded second cycle in the undo buffer.
		if s.active[id] {
			return s.exit(id)
		}
		return index
	}
	if s.claimed[id] || len(p.Blocks) >= maxStateBlocks {
		return s.exit(id)
	}
	n := &s.g.Nodes[id]
	b, stores, ok := n.localStep(id, false)
	if !ok || p.UndoWords+stores > maxStateWrites || s.insns+len(b.Body) > maxStateInstructions {
		return s.exit(id)
	}
	for _, dst := range n.Next {
		q := &s.g.Nodes[dst]
		if q.Owner != p.Owner || q.Start.M != p.Root.M || q.Start.X != p.Root.X ||
			q.PDepth != 0 || q.PStack != 0 || q.Start.Address>>16 != p.Root.Address>>16 {
			return s.exit(id)
		}
	}
	for _, e := range b.effects {
		p.Binary = p.Binary || e.Decimal
		p.CheckDB = p.CheckDB || e.CheckDB
	}
	// A sum over both arms bounds all paths, even after a join.
	p.UndoWords += stores
	s.insns += len(b.Body)
	index := len(p.Blocks)
	p.Blocks = append(p.Blocks, b)
	s.ids[id], s.active[id] = index, true
	next := s.visit(n.Next[0])
	p.Blocks[index].Next = next
	if b.Branch != nil {
		taken := s.visit(n.Next[1])
		p.Blocks[index].Taken = taken
	}
	delete(s.active, id)
	return index
}

// Propagate writes forwards around the same graph used for liveness.
// Only outputs of paths that actually reach a destination can escape there.
func (p *StatePlan) exitState(g *Graph) {
	may := make([]ir.ContinuationState, len(p.Blocks))
	for change := true; change; {
		change = false
		for i, b := range p.Blocks {
			mask := may[i]
			for _, e := range b.effects {
				mask |= e.Defs
			}
			for _, dst := range []int{b.Next, b.Taken} {
				if dst <= Leave {
					p.Exits[Leave-dst].Dirty |= mask
				}
				if dst >= 0 && mask&^may[dst] != 0 {
					may[dst] |= mask
					change = true
				}
			}
		}
	}
	for i, exit := range p.Exits {
		// Unknown observers demand every modified field. Only use the
		// destination's own backward proof to drop overwritten outputs.
		if live := g.Nodes[exit.Node].State; live != nil {
			p.Exits[i].Dirty &= live.In
		}
	}
}

// The alternative path keeps its original fallback. Charge the new
// guards, transfers, rollback log and duplicate instructions against
// field writes localized within one traversal. The score is static.
func (s *segment) worthwhile() bool {
	p := s.plan
	if s.repeat {
		return true
	}
	if p.CrossBlockWrites == 0 && p.RemovedWrites < 3 {
		return false
	}
	cost := ir.StateCost{
		Saved: p.LocalWrites,
		Setup: 6 + len(p.Exits) + bits.OnesCount16(uint16(p.Inputs)) + bits.OnesCount16(uint16(p.Outputs)),
		Extra: 4*s.insns + 2*len(p.Blocks),
		Retry: 2 * p.UndoWords,
	}
	return cost.Worthwhile()
}

func (g *Graph) addSegments() {
	g.Segments = make(map[string]int)
	tried := make([]bool, len(g.Nodes))
	claimed := make([]bool, len(g.Nodes))
	for _, p := range g.State {
		for _, b := range p.Blocks {
			if b.Depth == 0 {
				claimed[b.Node] = true
			}
		}
	}
	// Prefer natural headers to an arbitrary path through their interiors.
	// Alternate entries retain their public bodies and need no cloning.
	try := func(id int) {
		n := &g.Nodes[id]
		if tried[id] || claimed[id] || n.StateBarrier || len(n.Next) == 0 {
			return
		}
		tried[id] = true
		p := &StatePlan{Owner: n.Owner, Header: id, Root: n.Start, Kind: "linear"}
		s := segment{g: g, plan: p, claimed: claimed, ids: map[int]int{}, active: map[int]bool{}}
		if s.visit(id) != 0 || len(p.Exits) == 0 {
			g.Segments["boundary-or-no-exit"]++
			return
		}
		p.Exit, p.End = p.Exits[0].Node, p.Exits[0].Key
		p.exitState(g)
		if !p.solveStateRounds(g.Policy.Rounds) {
			g.Segments["no-state-saving"]++
			return
		}
		if s.repeat {
			p.Kind = "loop"
		} else if len(p.Exits) > 1 {
			p.Kind = "branch"
		}
		// Do not duplicate a scalar run solely to reproduce the ordinary
		// graph rewrite. Demand additional eliminations across guarded
		// accesses or a real loop with repeated state updates.
		if !s.worthwhile() {
			g.Segments["cost"]++
			return
		}
		g.Segments[p.Kind]++
		for _, b := range p.Blocks {
			claimed[b.Node] = true
		}
		g.State = append(g.State, p)
	}
	for _, l := range g.Loops {
		for _, id := range l.Entries {
			try(id)
		}
	}
	for i := range g.Nodes {
		try(i)
	}
}

// WorthCloning costs an alternate guarded implementation of an acyclic
// segment. The ordinary graph has already eliminated dead writes. Only
// additional work saved across blocks can pay for this second copy.
func (p *StatePlan) WorthCloning() bool {
	if p.Kind != "linear" && p.Kind != "branch" {
		return true
	}
	// If all memory accesses were proved up front, there is no
	// rollback log. Require one extra dead write per cloned block.
	if p.Addresses != nil && p.Addresses.NoRetry {
		return pricing.Estimate{Saved: p.CrossBlockWrites, Setup: len(p.Blocks)}.Net(1) >= 0
	}
	// Otherwise charge both sides of the state snapshot and the
	// control transfer through each possible continuation.
	return pricing.Estimate{Saved: p.CrossBlockWrites, Setup: 2 * len(p.Blocks), Retry: 2 * len(p.Exits)}.Net(1) > 0
}
