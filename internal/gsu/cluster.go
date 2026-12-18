package gsu

import "sort"

// A delayed literal R15 write immediately following LINK can have a
// continuation back in this slot. This is placement evidence only. It
// never authorizes a return edge or assumes that the callee preserves R11.
func (p *Program) linkContinuation(r *region) bool {
	n := len(r.ops)
	if n < 3 || !r.delayed || p.regions[r.end] == nil || p.dispatch(r.ops[0].pc) != p.dispatch(r.end) {
		return false
	}
	link, jump, slot := r.ops[n-3], r.ops[n-2], r.ops[n-1]
	return (jump.op == 0xff || jump.op == 0xaf) && link.op >= 0x91 && link.op <= 0x94 &&
		advance(link.pc, link.size) == jump.pc &&
		advance(jump.pc, int(link.op&15)) == r.end && slot.registerWrites()&(1<<11) == 0
}

// clusterPages pairs physical slots without changing the dispatch index.
// Prefer reciprocal short cuts, then calls with local continuations. A
// one-way ordinary transfer alone does not justify enlarging both bodies.
// As with placePages, LOOP predicts affinity, never the live R13 value.
func (p *Program) clusterPages(heads map[uint32]bool) map[uint32]uint32 {
	// Rotation can put the end and start of consecutive banks in one
	// physical slot. Keep these slots independent even for same-bank edges.
	mixed := make(map[uint32]bool)
	for j, i := range p.code {
		if j > 0 && p.code[j-1].pc>>16 != i.pc>>16 && p.dispatch(p.code[j-1].pc) == p.dispatch(i.pc) {
			mixed[p.dispatch(i.pc)] = true
		}
	}

	type pair struct {
		lo, hi      uint32
		short       [2]int
		calls, cuts int
	}
	pairs := make(map[[2]uint32]*pair)
	var last [2]uint32
	p.visitSuccessors(heads, func(from, to uint32) {
		a, b := p.dispatch(from), p.dispatch(to)
		if a == b || from>>16 != to>>16 || mixed[a] || mixed[b] || p.regions[to] == nil {
			return
		}
		// A conditional transfer may land on its own fallthrough.
		if last == [2]uint32{from, to} {
			return
		}
		last = [2]uint32{from, to}
		key := [2]uint32{min(a, b), max(a, b)}
		c := pairs[key]
		if c == nil {
			c = &pair{lo: key[0], hi: key[1]}
			pairs[key] = c
		}
		c.cuts++
		r := p.regions[from]
		if p.linkContinuation(r) {
			c.calls++
		}
		// Only straight-line, relative and LOOP edges across a nearby
		// boundary count as short. An absolute jump can cross it too.
		short := !r.delayed
		if r.delayed {
			op := r.ops[len(r.ops)-2].op
			short = op >= 5 && op <= 15 || op == 0x3c
		}
		if c.hi == c.lo+1 && short {
			c.short[a-c.lo]++
		}
	})

	var candidates []*pair
	for _, c := range pairs {
		if c.calls > 0 || min(c.short[0], c.short[1]) > 0 {
			candidates = append(candidates, c)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if x, y := min(a.short[0], a.short[1]), min(b.short[0], b.short[1]); x != y {
			return x > y
		}
		if a.calls != b.calls {
			return a.calls > b.calls
		}
		if a.cuts != b.cuts {
			return a.cuts > b.cuts
		}
		if a.lo != b.lo {
			return a.lo < b.lo
		}
		return a.hi < b.hi
	})

	// Greedy disjoint matching bounds each function to two slots. Never
	// redirect an owner again or emit a second copy of a shared target.
	owners := make(map[uint32]uint32)
	used := make(map[uint32]bool)
	for _, c := range candidates {
		if !used[c.lo] && !used[c.hi] {
			owners[c.hi] = c.lo
			used[c.lo], used[c.hi] = true, true
		}
	}
	return owners
}
