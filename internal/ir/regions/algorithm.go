package regions

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// AlgorithmPlan is a closed traversal or a consecutive sequence of calls
// inside a traversal. It has exactly one continuation and no rollback. The
// ordinary entry remains available when any precondition fails.
type AlgorithmPlan struct {
	MirrorDB                        bool
	DirectEnd                       uint32
	Repeated                        bool
	Instructions                    int
	Chain, Math, NonzeroX, Products bool
}

func algorithmInstruction(ins []ir.Op, m, x uint8) (ir.RegionEffect, uint8, bool) {
	e := ir.RegionEffect{M: m, NextM: m}
	if len(ins) == 1 {
		var set, mask uint8
		switch v := ins[0].(type) {
		case ir.RepFlags:
			mask = v.Mask
		case ir.SepFlags:
			mask = v.Mask
			set = 1
		case ir.BitSetMem:
			return e, x, v.Width == 2-int(m)
		case ir.BitClearMem:
			return e, x, v.Width == 2-int(m)
		}
		if mask != 0 {
			if mask&0x20 != 0 {
				e.NextM = set
			}
			if mask&0x10 != 0 {
				x = set
			}
			return e, x, mask&^0x31 == 0
		}
	}
	e, ok := ir.MemoryInstruction(ins, m, x)
	return e, x, ok
}

// AlgorithmPlans keeps the current lowerings as fallbacks. New complete
// plans run first. More limited plans at interior labels are still usable
// from other entries and on any guard failure.
func (g *Graph) AlgorithmPlans() map[ir.HandlerKey][]*StatePlan {
	plans := g.MemoryPlans(true)
	if g.Algorithms == nil {
		g.Algorithms = g.Lift()
	}
	used := map[int]bool{}
	add := func(p *StatePlan) {
		key := g.Nodes[p.Owner].Start
		plans[key] = append(plans[key], p)
		g.State = append(g.State, p)
		for _, n := range p.Blocks {
			if n.Depth == 0 {
				used[n.Node] = true
			}
		}
	}
	for i, l := range g.Algorithms.Loops {
		r := &g.Loops[i]
		if z := g.Algorithms.Scatter(i); z != nil && !used[z.Header] {
			start, last := &g.Nodes[z.Header], &g.Nodes[z.Exit]
			if start.Owner == last.Owner && sameStatus(start, last, true) {
				p := &StatePlan{Kind: "scatter", Scatter: z, Header: z.Header, Owner: start.Owner, Exit: z.Exit, Root: start.Start, End: last.Start, PDepth: start.PDepth, PStack: start.PStack, StackBytes: 2, Binary: true}
				for _, id := range z.Members {
					n := g.Nodes[id]
					p.Blocks = append(p.Blocks, StateNode{Node: id, PC: n.Start.Address, Last: n.Last.Address})
				}
				add(p)
				continue
			}
		}
		if l.Header < 0 || len(r.Guards) != 0 || l.Step == 0 || len(l.Calls) < 2 || g.Nodes[l.Header].Start.X != 1 {
			continue
		}
		if len(r.Exits) == 1 && r.Exits[0].Reason == "branch" {
			if p := g.algorithmRegion(&r.Region, l.Header, r.Exits[0].To, false, false); p != nil && !used[l.Header] {
				add(p)
				continue
			}
		}
		// A chain can also be used when another arm contains an opaque
		// dispatch, status change, or external callback.
		for _, id := range l.Calls {
			if used[id] {
				continue
			}
			var best *StatePlan
			for next, k := id, 0; k < 24; k++ {
				n := &g.Nodes[next]
				if used[next] || n.Site == nil || len(n.Site.Resumes) != 1 || !slices.Contains(l.Members, next) {
					break
				}
				next = n.Site.Resumes[0].To
				if next < 0 || next == id {
					break
				}
				p := g.algorithmRegion(&r.Region, id, next, true, false)
				if p == nil {
					p = g.algorithmRegion(&r.Region, id, next, true, true)
				}
				if p == nil {
					break
				}
				if k >= 1 || p.Algorithm.Instructions >= 32 || p.Algorithm.NonzeroX && p.Calls > 1 {
					best = p
				}
			}
			if best != nil {
				add(best)
			}
		}
	}
	// If a complete loop crosses an opaque edge, its child routines
	// can still contain reusable, fully proved table transformations.
	// Keep these inside the caller activation and pin its typed resume.
	nested := make([]bool, len(g.Nodes))
	for i, l := range g.Algorithms.Loops {
		if l.Step == 0 || len(l.Calls) == 0 {
			continue
		}
		for _, id := range g.Expanded(g.Loops[i]) {
			nested[id] = true
		}
	}
	for id, inside := range nested {
		if !inside || used[id] {
			continue
		}
		n := &g.Nodes[id]
		site := n.Site
		if n.Start.X != 1 || site == nil || site.Entry < 0 || len(site.Resumes) != 1 {
			continue
		}
		resume := site.Resumes[0]
		if resume.Fragment < 0 || resume.Guarded || resume.To == id {
			continue
		}
		f := &g.Fragments[resume.Fragment]
		if len(f.Members) < 4 || len(f.Calls) != 0 || len(f.Exits) != 0 {
			continue
		}
		scope := Region{Members: []int{id}, Calls: []Invoke{{At: id, Fragment: resume.Fragment, Resume: resume.To}}}
		if p := g.algorithmRegion(&scope, id, resume.To, true, false); p != nil && p.Traversal.TableReads >= 2 && p.Algorithm.Instructions >= 32 {
			add(p)
		}
	}
	// An unrolled traversal can use the same machinery. A repeated direct
	// callee and the typed continuations identify its component operations.
	for id := range g.Nodes {
		f := g.Algorithms.Functions[id]
		if f == nil || len(f.Calls) < 2 {
			continue
		}
		for _, start := range f.Calls {
			if used[start] {
				continue
			}
			var scope Region
			entry := g.Nodes[start].Site.Entry
			if entry < 0 {
				continue
			}
			end := start
			for len(scope.Calls) < 8 {
				site := g.Nodes[end].Site
				if site == nil || site.Entry != entry || len(site.Resumes) != 1 || used[end] || slices.Contains(scope.Members, end) {
					break
				}
				resume := site.Resumes[0]
				if resume.Fragment < 0 || resume.To < 0 || resume.Guarded || resume.To == start {
					break
				}
				scope.Members = append(scope.Members, end)
				scope.Calls = append(scope.Calls, Invoke{At: end, Fragment: resume.Fragment, Resume: resume.To})
				end = resume.To
			}
			if len(scope.Calls) < 2 || slices.Contains(scope.Members, end) {
				continue
			}
			if p := g.algorithmRegion(&scope, start, end, true, false); p != nil && p.Algorithm.Products {
				p.Algorithm.Repeated = true
				add(p)
			}
		}
	}
	return plans
}

func (g *Graph) algorithmRegion(scope *Region, header, exit int, chain, nonzero bool) *StatePlan {
	if exit < 0 {
		return nil
	}
	r, end := &g.Nodes[header], &g.Nodes[exit]
	if r.Start.X > 1 || nonzero && (r.Start.X != 1 || !chain) || r.Owner != end.Owner || !sameStatus(r, end, true) || r.Start.M != end.Start.M || r.Start.X != end.Start.X {
		return nil
	}
	check := LoopCheck{}
	b := expansion{nonzero: nonzero, traversal: true, algorithm: true, graph: g, root: header, exit: exit, m: r.Start.M, x: r.Start.X, check: &check}
	start := b.expand(&frame{scope: scope, seen: map[int]*step{}}, header, 0)
	if start == nil || check.Cut != "" || b.visits > maxStateVisits {
		return nil
	}
	const fields = ir.ChangedA | ir.ChangedX | ir.ChangedY | ir.ChangedC | ir.ChangedN | ir.ChangedZ | ir.ChangedV | ir.ChangedP
	p := &StatePlan{Kind: "algorithm", Algorithm: &AlgorithmPlan{Chain: chain}, PDepth: r.PDepth, PStack: r.PStack, Header: header, Owner: r.Owner, Exit: exit, Root: r.Start, End: end.Start,
		Traversal: &TraversalPlan{}, Recovery: &RecoveryPlan{}, Inputs: fields, Outputs: fields,
		Addresses: &AddressPlan{NoRetry: true, IndependentPB: true, ops: map[addressSite]Access{}}}
	if p.flatten(start, b.cycle) != "" || !g.algorithmWindows(p) {
		return nil
	}
	p.Binary = true
	p.Algorithm.Products = p.localProducts()
	if p.Algorithm.Products {
		for key, a := range p.Addresses.ops {
			if a.Hardware {
				a.LocalProduct = true
				p.Addresses.ops[key] = a
			}
		}
	}
	if nonzero {
		in := p.indexInputs()
		for i, n := range p.Blocks {
			if !n.assumeX {
				continue
			}
			d := n.StackIn
			f := in[i]
			for _, op := range n.Body {
				f.step(op, &d)
			}
			if f.changed&ir.ChangedX != 0 {
				return nil
			}
			p.Algorithm.NonzeroX = true
		}
		if !p.Algorithm.NonzeroX {
			return nil
		}
	}
	return p
}

// Prove all WRAM and table accesses in guest order. Do not hoist table
// contents or assume fields in different views are disjoint. Store windows
// exclude every live guest return address and register save.
func (g *Graph) algorithmWindows(p *StatePlan) bool {
	var writes []TraversalWindow
	bounds := map[int]map[[2]int]uint32{}
	for i, n := range p.Blocks {
		for j, ins := range n.Body {
			for k, raw := range ins {
				s, width, rd, wr := ir.MemoryOperand(raw)
				if !rd && !wr {
					continue
				}
				if width < 1 || width > 2 || s.Offset > 0xffff || s.AddressParameter != nil {
					return false
				}
				high := s.Offset + uint32(width)
				if s.Index != nil {
					if *s.Index != ir.X && *s.Index != ir.Y {
						return false
					}
					if n.XWidths[j] != 0 {
						high += 255
					} else {
						if *s.Index != ir.X {
							return false
						}
						owner := g.Nodes[n.Node].Owner
						if bounds[owner] == nil {
							if owner == p.Owner {
								return false
							} // The public label could bypass earlier owner guards.
							bounds[owner] = g.Algorithms.IndexBounds(g.Algorithms.Functions[owner].Members, owner)
						}
						x, ok := bounds[owner][[2]int{n.Node, j}]
						if !ok || x > 65535 {
							return false
						}
						high += x
					}
				}
				if s.Kind == ir.AbsoluteBank {
					p.Algorithm.MirrorDB = true
				}
				if s.Kind == ir.Direct {
					p.Algorithm.DirectEnd = max(p.Algorithm.DirectEnd, high)
				}
				a := Access{Covered: true}
				switch {
				case s.Index == nil && (s.Kind == ir.AbsoluteBank && s.Bank == nil || s.Kind == ir.Long && s.Bank != nil && (*s.Bank&0x40) == 0) &&
					(wr && !rd && width == 1 && s.Offset >= 0x4202 && s.Offset <= 0x4206 || rd && !wr && s.Offset >= 0x4214 && high <= 0x4218):
					p.Algorithm.Math = true
					a.Hardware = true
				case (s.Kind == ir.Long && s.Bank != nil || s.Kind == ir.AbsoluteBank && s.Bank == nil) && !wr && s.Offset >= 0x8000 && high <= 0x10000:
					a.BusRead = true
					p.Traversal.TableReads++
				case (s.Kind == ir.Direct || s.Kind == ir.AbsoluteBank || s.Kind == ir.WorkRAM) && s.Bank == nil && high <= 0x2000:
					if wr {
						w := TraversalWindow{First: s.Offset, End: high, Write: true}
						if s.Kind == ir.Direct {
							w.Kind = ir.Direct
						}
						writes = append(writes, w)
					}
				default:
					return false
				}
				p.Addresses.Checks++
				p.Addresses.ops[addressSite{i, j, k}] = a
			}
		}
	}
	slices.SortFunc(writes, func(a, b TraversalWindow) int {
		if a.Kind != b.Kind {
			if a.Kind == ir.Direct {
				return -1
			}
			return 1
		}
		return int(a.First) - int(b.First)
	})
	for _, w := range writes {
		last := len(p.Traversal.Entry) - 1
		if last >= 0 && p.Traversal.Entry[last].Kind == w.Kind && p.Traversal.Entry[last].End >= w.First {
			old := &p.Traversal.Entry[last]
			old.End = max(old.End, w.End)
		} else {
			p.Traversal.Entry = append(p.Traversal.Entry, w)
		}
	}
	return true
}

// returnLeaf follows only a direct, in-bank conditional transfer to a
// single, known return block. The label has no independent activation.
func (g *Graph) returnLeaf(n *Node) (int, bool) {
	if len(n.Next) != 1 || len(n.External) != 1 || len(n.Exit.Edges) != 2 || n.Exit.Edges[0].Kind != ir.FlowNext || n.Exit.Edges[1] != n.External[0] {
		return 0, false
	}
	edge := n.External[0]
	if edge.Target >= 0 || edge.Kind != ir.FlowTaken || edge.PC>>16 != n.Last.Address>>16 || edge.M != n.Last.M || edge.X != n.Last.X {
		return 0, false
	}
	for id := range g.Algorithms.Functions {
		e := &g.Nodes[id]
		if e.Start == (ir.HandlerKey{Address: edge.PC, M: edge.M, X: edge.X}) && e.Return == "rts" && e.Site == nil && len(e.Next) == 0 && len(e.External) == 0 {
			return id, true
		}
	}
	return 0, false
}

// Forward a product only if every read is dominated by a complete pair.
// The bus observer guard makes the final latch, product and access count
// the observable outputs. Division and partially defined pairs stay on
// the existing bus path. A zero count leaves both original latches alone.
func (p *StatePlan) localProducts() bool {
	if !p.Algorithm.Math {
		return false
	}
	// State 0 has neither latch, 1 has only the multiplicand, and 2
	// has both. Keep alternatives distinct at joins (including backedges).
	type point struct{ block, state int }
	todo := []point{{}}
	seen := make([][3]bool, len(p.Blocks))
	for len(todo) != 0 {
		at := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		i, state := at.block, at.state
		if i < 0 {
			if state == 1 {
				return false
			}
			continue
		}
		if seen[i][state] {
			continue
		}
		seen[i][state] = true
		b := &p.Blocks[i]
		for j, ins := range b.Body {
			for k, raw := range ins {
				if !p.Addresses.Access(i, j, k).Hardware {
					continue
				}
				s, _, _, _ := ir.MemoryOperand(raw)
				switch s.Offset {
				case 0x4202:
					state = max(state, 1)
				case 0x4203:
					if state == 0 {
						return false
					}
					state = 2
				case 0x4216, 0x4217:
					if state != 2 {
						return false
					}
				default:
					return false
				}
			}
		}
		todo = append(todo, point{b.Next, state})
		if b.Branch != nil {
			todo = append(todo, point{b.Taken, state})
		}
	}
	return true
}

// FillPlans contracts complete memory traversals after region selection.
func (g *Graph) FillPlans() {
	if g.Algorithms == nil {
		g.Algorithms = g.Lift()
	}
	for _, p := range g.State {
		if p.Memory != nil {
			p.Fill = g.Algorithms.Fill(p)
		}
	}
}
