package regions

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// One bit for each of RTS / RTL times the four possible M/X pairs.
// This finite lattice needs no path-length, nesting or iteration limit.
type returns uint8

func mode(long bool, k ir.HandlerKey) returns {
	bit := k.M*2 + k.X
	if long {
		bit += 4
	}
	return 1 << bit
}

// Only a genuine return seeds a fact. A call inherits facts from a
// continuation once the child has a path back with that exact frame kind
// and exit width. A recursive cycle alone cannot supply such a path.
func (g *Graph) possibleReturns() []returns {
	out := make([]returns, len(g.Nodes))
	users := make([][]int, len(g.Nodes))
	var work []int
	queued := make([]bool, len(g.Nodes))
	for i, n := range g.Nodes {
		if n.Return != "" {
			out[i] = mode(n.Return == "rtl", n.Last)
			work = append(work, i)
			queued[i] = true
		}
		for _, to := range n.Next {
			users[to] = append(users[to], i)
		}
		if s := n.Site; s != nil && s.Entry >= 0 {
			users[s.Entry] = append(users[s.Entry], i)
			for _, r := range s.Resumes {
				users[r.To] = append(users[r.To], i)
			}
		}
	}
	for len(work) > 0 {
		id := work[len(work)-1]
		work = work[:len(work)-1]
		queued[id] = false
		for _, i := range users[id] {
			n := &g.Nodes[i]
			before := out[i]
			for _, to := range n.Next {
				out[i] |= out[to]
			}
			if s := n.Site; s != nil && s.Entry >= 0 {
				for _, r := range s.Resumes {
					if out[s.Entry]&mode(s.Kind == "jsl", g.Nodes[r.To].Start) != 0 {
						out[i] |= out[r.To]
					}
				}
			}
			if before != out[i] && !queued[i] {
				work = append(work, i)
				queued[i] = true
			}
		}
	}
	return out
}

type fragmentKey struct {
	entry int
	want  returns
}

func (g *Graph) solve() {
	facts := g.possibleReturns()
	ids := make(map[fragmentKey]int)
	var keys []fragmentKey
	for i := range g.Nodes {
		n := &g.Nodes[i]
		if n.Tail {
			g.Stats.IndexedTails++
			if len(n.Next) > 0 {
				g.Stats.LinkedTails++
			}
		}
		if n.Boundary != "" {
			g.Stats.Boundaries[n.Boundary]++
		}
		s := n.Site
		if s == nil {
			continue
		}
		if s.Kind == "indexed" {
			g.Stats.Indexed++
		} else if s.Target != nil {
			g.Stats.Direct++
		}
		matched, guarded := false, false
		for j := range s.Resumes {
			r := &s.Resumes[j]
			guarded = guarded || r.Guarded
			if s.Entry < 0 {
				continue
			}
			k := fragmentKey{s.Entry, mode(s.Kind == "jsl", g.Nodes[r.To].Start)}
			if facts[k.entry]&k.want == 0 {
				r.Reason = "no_matching_return"
				continue
			}
			if _, ok := ids[k]; !ok {
				ids[k] = len(keys)
				keys = append(keys, k)
			}
			r.Fragment = ids[k]
			matched = true
		}
		if matched {
			g.Stats.Matched++
		} else if s.Entry >= 0 && n.Boundary == "" {
			g.Stats.Boundaries["no_matching_return"]++
		}
		if guarded {
			g.Stats.Guarded++
		}
	}
	// Allocate all fragment IDs first. A recursive child can refer to itself.
	for _, k := range keys {
		g.Fragments = append(g.Fragments, g.fragment(k, facts))
	}
	g.Stats.Fragments = len(g.Fragments)
	g.loops()
}
