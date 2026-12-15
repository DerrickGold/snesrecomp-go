package regions

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// RecoveryPlan distinguishes a real continuation from a speculative abort.
// Restarts maps a private block to the one-based public exit selected if
// speculation subsequently fails. Only the owning function can be resumed.
type RecoveryPlan struct {
	Cuts     []RegionCut `json:",omitempty"`
	Restarts map[int]int `json:",omitempty"`
}

type RegionCut struct {
	Block  int
	Taken  bool
	Target int
	Reason string
	Exit   int `json:",omitempty"`
}

// ResumePlans adds recovery edges before liveness. Selection and expansion
// budgets are unchanged. Local segments already have real side exits.
func (g *Graph) ResumePlans(wide bool) map[ir.HandlerKey][]*StatePlan {
	return g.planState(wide, planExits)
}

func (g *Graph) recover(p *StatePlan) {
	r := &RecoveryPlan{}
	p.Recovery = r
	valid := func(id int) bool {
		if id < 0 || id >= len(g.Nodes) || id == p.Header {
			return false
		}
		to := &g.Nodes[id]
		return to.Owner == p.Owner && to.PDepth == p.PDepth && to.PStack == p.PStack &&
			to.Start.M == p.Root.M && to.Start.X == p.Root.X && to.Start.Address>>16 == p.Root.Address>>16
	}
	add := func(id int) int {
		if len(p.Exits) == 0 {
			p.Exits = append(p.Exits, StateExit{Node: p.Exit, Key: p.End})
		}
		for i, e := range p.Exits {
			if e.Node == id {
				return i + 1
			}
		}
		p.Exits = append(p.Exits, StateExit{Node: id, Key: g.Nodes[id].Start})
		return len(p.Exits)
	}
	for i := range p.Blocks {
		b := &p.Blocks[i]
		if b.Branch == nil {
			continue
		}
		n := &g.Nodes[b.Node]
		for arm, edge := range []*int{&b.Next, &b.Taken} {
			if *edge != Retry {
				continue
			}
			cut := RegionCut{Block: i, Taken: arm == 1, Target: n.Next[arm]}
			switch {
			case b.Depth != 0:
				cut.Reason = "nested"
			case b.StackOut != 0:
				cut.Reason = "stack"
			case !valid(cut.Target):
				cut.Reason = "context"
			default:
				cut.Exit = add(cut.Target)
				cut.Reason = "continue"
				*edge = Leave - (cut.Exit - 1)
			}
			r.Cuts = append(r.Cuts, cut)
		}
	}

	// A callee cannot jump to a caller label with a live guest frame.
	// Checkpoint at the outer call block only when an unfinished nested
	// path can actually abort. Stop at its return, including shared joins.
	for i, b := range p.Blocks {
		if i == 0 || b.Depth != 0 || b.CallBytes == 0 || b.StackIn != 0 || !valid(b.Node) {
			continue
		}
		seen := make(map[int]bool)
		var cut func(int) bool
		cut = func(j int) bool {
			if j <= 0 || seen[j] || p.Blocks[j].Depth == 0 {
				return false
			}
			seen[j] = true
			q := p.Blocks[j]
			if q.Branch != nil && (q.Taken == Retry || q.Next == Retry || cut(q.Taken)) {
				return true
			}
			return cut(q.Next)
		}
		if cut(b.Next) {
			if r.Restarts == nil {
				r.Restarts = make(map[int]int)
			}
			r.Restarts[i] = add(b.Node)
		}
	}
}
