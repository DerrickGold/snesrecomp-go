package ir

import "sort"

// HandlerKey identifies an exact compiled entry or transfer instruction.
type HandlerKey struct {
	Address uint32
	M, X    uint8
}

// An indexed exit is still opaque to every proof of closed control flow.
// The link is conditional on the live word read at this position.
type HandlerLink struct {
	Handler, Site, Target HandlerKey
	Position, Next        uint16
}

type ThreadedRoutine struct {
	Labels []HandlerKey
	Sites  []HandlerKey
}

func (f RoutineFlow) ThreadedRoutine() *ThreadedRoutine {
	if len(f.Blocks) == 0 || len(f.Blocks) > maxThreadedBlocks {
		return nil
	}
	r := new(ThreadedRoutine)
	for _, b := range f.Blocks {
		r.Labels = append(r.Labels, HandlerKey{b.PC, b.M, b.X})
		if b.Exit.Indexed != nil {
			r.Sites = append(r.Sites, *b.Exit.Indexed)
		}
	}
	return r
}

// Members of a region borrow the same activation. A bounded region shares a
// single copy of each body and needs no C recursion, even for cyclic lists.
type ThreadedPlan struct {
	Owner    HandlerKey
	Selector int
	Guards   map[HandlerKey][]HandlerKey
}

const (
	maxThreadedHandlers      = 8
	maxThreadedChainHandlers = 2 * maxThreadedHandlers
	maxThreadedBlocks        = 96
	maxThreadedGuards        = 3
)

func handlerLess(a, b HandlerKey) bool {
	if a.Address != b.Address {
		return a.Address < b.Address
	}
	if a.M != b.M {
		return a.M < b.M
	}
	return a.X < b.X
}

// PlanThreadedRegions ranks continuations by independent ROM positions,
// favoring adjacent handlers with zero or one operand word. Neither frequency nor
// agreement across all seen positions proves exhaustiveness.
func PlanThreadedRegions(routines map[HandlerKey]*ThreadedRoutine, links []HandlerLink) map[HandlerKey]*ThreadedPlan {
	type edge struct{ from, site, to HandlerKey }
	type rank struct {
		edge
		adjacent, next, total int
		selected, chained     bool
	}
	scores := map[edge]*rank{}
	for _, l := range links {
		r := routines[l.Handler]
		if r == nil || routines[l.Target] == nil || l.Handler == l.Target ||
			l.Handler.Address>>16 != l.Site.Address>>16 || l.Site.Address>>16 != l.Target.Address>>16 ||
			l.Site.X != 0 || l.Site.X != l.Target.X || l.Site.M != l.Target.M {
			continue
		}
		for _, site := range r.Sites {
			if site != l.Site {
				continue
			}
			e := edge{l.Handler, l.Site, l.Target}
			if scores[e] == nil {
				scores[e] = &rank{edge: e}
			}
			scores[e].total++
			// A handler can consume one operand word (for example a
			// callback pointer). Count those steps before the region
			// budget fills with less frequent one-word links.
			switch l.Next - l.Position {
			case 2:
				scores[e].next++
				scores[e].adjacent++
			case 4:
				scores[e].adjacent++
			}
			break
		}
	}
	var ranked []*rank
	for _, s := range scores {
		ranked = append(ranked, s)
	}
	sort.Slice(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if a.adjacent != b.adjacent {
			return a.adjacent > b.adjacent
		}
		if a.next != b.next {
			return a.next > b.next
		}
		if a.total != b.total {
			return a.total > b.total
		}
		if a.from != b.from {
			return handlerLess(a.from, b.from)
		}
		if a.site != b.site {
			return handlerLess(a.site, b.site)
		}
		return handlerLess(a.to, b.to)
	})
	groups := map[HandlerKey][]HandlerKey{}
	plans := map[HandlerKey]*ThreadedPlan{}
	group := func(k HandlerKey) []HandlerKey {
		if groups[k] == nil {
			return []HandlerKey{k}
		}
		return groups[k]
	}
	var deferred []*rank
	attach := func(e *rank, limit int) {
		if p := plans[e.from]; p != nil && len(p.Guards[e.site]) >= maxThreadedGuards {
			return
		}
		a, b := group(e.from), group(e.to)
		if a[0] != b[0] {
			if len(a)+len(b) > limit {
				if limit == maxThreadedHandlers {
					deferred = append(deferred, e)
				}
				return
			}
			members := append(append([]HandlerKey{}, a...), b...)
			// Distinct entry points can own overlapping decoded tails.
			// A label must unambiguously identify a single owner here.
			labels := make(map[HandlerKey]bool)
			overlap := false
			for _, k := range members {
				for _, label := range routines[k].Labels {
					if labels[label] {
						overlap = true
					}
					labels[label] = true
				}
			}
			if overlap || len(labels) > maxThreadedBlocks {
				return
			}
			for i, k := range members {
				groups[k] = members
				if plans[k] == nil {
					plans[k] = &ThreadedPlan{Guards: map[HandlerKey][]HandlerKey{}}
				}
				plans[k].Owner, plans[k].Selector = members[0], i
			}
		}
		p := plans[e.from]
		p.Guards[e.site] = append(p.Guards[e.site], e.to)
		e.selected = true
	}
	for _, e := range ranked {
		attach(e, maxThreadedHandlers)
	}
	if len(deferred) == 0 {
		return plans
	}

	// Keep every existing guard. Allow a second join only for a chain
	// meeting a selected edge at the same handler, widths and ROM cursor.
	// Sharing a handler alone is insufficient: it may occur in unrelated
	// lists. Freeze the evidence before extending any group so a new
	// bridge cannot justify further growth. The block, overlap and
	// per-site guard checks still apply to the entire merged region.
	type cursor struct {
		handler HandlerKey
		x       uint16
	}
	incoming, outgoing := map[cursor]bool{}, map[cursor]bool{}
	for _, l := range links {
		if e := scores[edge{l.Handler, l.Site, l.Target}]; e != nil && e.selected {
			incoming[cursor{l.Target, l.Next}] = true
			outgoing[cursor{l.Handler, l.Position}] = true
		}
	}
	for _, l := range links {
		if incoming[cursor{l.Handler, l.Position}] || outgoing[cursor{l.Target, l.Next}] {
			if e := scores[edge{l.Handler, l.Site, l.Target}]; e != nil {
				e.chained = true
			}
		}
	}
	for _, e := range deferred {
		if e.chained {
			attach(e, maxThreadedChainHandlers)
		}
	}
	return plans
}
