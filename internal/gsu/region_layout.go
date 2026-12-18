package gsu

import (
	"fmt"
	"slices"
	"strings"
)

// Use decoded edges, including candidate returns, as placement hints only.
// The selected order does not change which control transfers can execute.
// Each owner covers up to eight 256-byte chunks in at most two intervals.
// This keeps both the prior paired-page size bound and a small exit check.
const regionShift = 8

func (p *Program) shift() uint {
	if p.fine {
		return regionShift
	}
	return dispatchShift
}

func adjacentRuns(slots []uint32, visit func(first, last uint32)) {
	for j := 0; j < len(slots); {
		first := slots[j]
		j++
		for j < len(slots) && slots[j] == slots[j-1]+1 {
			j++
		}
		visit(first, slots[j-1])
	}
}

func outsideRegions(slots []uint32) string {
	var checks []string
	adjacentRuns(slots, func(lo, hi uint32) {
		checks = append(checks, fmt.Sprintf("(g->pc - 0x%06xu >= %du)", lo<<regionShift, (hi-lo+1)<<regionShift))
	})
	return "(" + strings.Join(checks, " && ") + ")"
}

type chunkEdge struct{ from, to uint32 }

// An exit in both directions gives two opportunities for elimination.
// Prefer retaining the full path through a cycle over another isolated
// edge. An inferred return contributes only placement evidence.
func (p *Program) regionLayout(heads map[uint32]bool, returns map[uint32][]uint32) {
	if !p.usesIndex(p.bias) || len(p.code) == 0 {
		return
	}
	singletons := make(map[uint32]bool)
	for _, op := range p.code {
		slot := op.pc >> regionShift
		singletons[slot] = true
	}
	first := p.code[0].pc >> regionShift
	span := (p.code[len(p.code)-1].pc >> regionShift) - first + 1
	if span > 4096 || span > uint32(len(singletons))*64 {
		return
	}

	var edges []layoutEdge
	before := 0
	add := func(from, to uint32) {
		if from>>16 != to>>16 || p.regions[to] == nil || from>>regionShift == to>>regionShift {
			return
		}
		if p.group(from) != p.group(to) {
			before++
		}
		r := p.regions[from]
		near := !r.delayed
		if r.delayed {
			op := r.ops[len(r.ops)-2].op
			near = op >= 5 && op <= 15
		}
		edges = append(edges, layoutEdge{chunkEdge{from >> regionShift, to >> regionShift}, near})
	}
	p.visitSuccessors(heads, add)
	for pc, targets := range returns {
		for _, target := range targets {
			add(pc, target)
		}
	}
	if before == 0 {
		return
	}

	// Try both rankings. Use only the actual number of cuts to accept
	// a change. Equal scores keep the unweighted placement.
	chunks, owner, after := mergeRegions(singletons, edges, false)
	forward, local, cuts := mergeRegions(singletons, edges, true)
	if cuts < after {
		chunks, owner, after = forward, local, cuts
	}
	// Never trade the indexed dispatcher for a search or add table
	// bytes when the new partition does not remove any static cuts.
	if after >= before {
		return
	}
	p.fine = true
	p.bias = 0
	p.owners = owner
	p.Report.DispatchBias = 0
	p.Report.DispatchSlots = span
	p.Report.DispatchGroups = len(owner)
	p.Report.LayoutCutsBefore = before
	p.Report.LayoutCutsAfter = after
	for slot, group := range chunks {
		if group[0] != slot {
			panic("inconsistent region owner")
		}
		p.Report.RegionGroups = append(p.Report.RegionGroups, group)
	}
	slices.SortFunc(p.Report.RegionGroups, func(a, b []uint32) int { return int(a[0]) - int(b[0]) })
}

type layoutEdge struct {
	chunkEdge
	near bool // sequential or relative transfer
}

// A relative branch or fallthrough often keeps a loop together. Give
// it one extra vote during ranking only. Never let a single edge pass
// the two-link requirement for a discontinuous group.
func mergeRegions(singletons map[uint32]bool, edges []layoutEdge, local bool) (map[uint32][]uint32, map[uint32]uint32, int) {
	chunks := make(map[uint32][]uint32, len(singletons))
	owner := make(map[uint32]uint32, len(singletons))
	for slot := range singletons {
		chunks[slot] = []uint32{slot}
		owner[slot] = slot
	}
	type linkWeight struct{ count, score int }
	// Matching rounds merge disjoint neighbors. Recompute weights after
	// each round so links to a common helper count toward the same owner.
	type candidate struct {
		a, b        uint32
		score, runs int
		slots       []uint32
	}
	for {
		arcs := make(map[chunkEdge]linkWeight)
		for _, edge := range edges {
			a, b := owner[edge.from], owner[edge.to]
			if a != b {
				key := chunkEdge{a, b}
				w := arcs[key]
				w.count++
				w.score++
				if local && edge.near {
					w.score++
				}
				arcs[key] = w
			}
		}
		var choices []candidate
		for edge, fwd := range arcs {
			a, b := edge.from, edge.to
			rev := arcs[chunkEdge{b, a}]
			if a > b && rev.count != 0 || len(chunks[a])+len(chunks[b]) > 8 {
				continue
			}
			if a > b {
				a, b = b, a
			}
			slots := append(slices.Clone(chunks[a]), chunks[b]...)
			slices.Sort(slots)
			runs := 0
			adjacentRuns(slots, func(_, _ uint32) { runs++ })
			if runs > 2 || runs == 2 && fwd.count+rev.count == 1 {
				continue
			}
			choices = append(choices, candidate{a, b, fwd.score + rev.score + min(fwd.score, rev.score), runs, slots})
		}
		if len(choices) == 0 {
			break
		}
		slices.SortFunc(choices, func(a, b candidate) int {
			if a.score != b.score {
				return b.score - a.score
			}
			if a.runs != b.runs {
				return a.runs - b.runs
			}
			if len(a.slots) != len(b.slots) {
				return len(a.slots) - len(b.slots)
			}
			if a.a != b.a {
				return int(a.a) - int(b.a)
			}
			return int(a.b) - int(b.b)
		})
		used := make(map[uint32]bool)
		for _, c := range choices {
			if used[c.a] || used[c.b] {
				continue
			}
			used[c.a], used[c.b] = true, true
			for _, slot := range chunks[c.b] {
				owner[slot] = c.a
			}
			chunks[c.a] = c.slots
			delete(chunks, c.b)
		}
	}
	after := 0
	for _, edge := range edges {
		if owner[edge.from] != owner[edge.to] {
			after++
		}
	}

	return chunks, owner, after
}
