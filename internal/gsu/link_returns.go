package gsu

import "slices"

// Bound both the dataflow at a shared join and the generated comparisons
// at a return. An omitted caller still takes the normal indirect exit.
const maxReturnTargets = 4

func (o nativeOp) writesLink() bool {
	// RPIX is an implicit result and isn't in registerWrites.
	return o.registerWrites()&(1<<11) != 0 || o.op == 0x4c && o.alt&1 != 0 && o.dst == 11
}

func (r *region) linkReturn() bool {
	if r == nil || !r.delayed || r.exit != (operands{}) {
		return false
	}
	jump := r.ops[len(r.ops)-2]
	return jump.op == 0x9b && jump.alt&1 == 0 // JMP R11, never LJMP
}

// returnTargets predicts continuations before page placement. Propagate
// LINK + literal R15 calls through clean same-bank successors until a
// possible R11 overwrite or a computed transfer. LOOP's predicted target
// is only an affinity hint here too. None of this proves the live R11:
// a callee can always be entered independently or resumed under a new grant.
func (p *Program) returnTargets(heads map[uint32]bool) map[uint32][]uint32 {
	type arrival struct{ pc, continuation uint32 }
	var queue []arrival
	next := make(map[uint32][]uint32)
	p.visitSuccessors(heads, func(from, to uint32) {
		if from>>16 != to>>16 || p.regions[to] == nil {
			return
		}
		r := p.regions[from]
		n := len(r.ops)
		if r.delayed && n >= 3 {
			link, jump, slot := r.ops[n-3], r.ops[n-2], r.ops[n-1]
			// Unlike linkContinuation, the continuation need not yet
			// share a physical slot with the call.
			if (jump.op == 0xff || jump.op == 0xaf) && jump.alt == 0 &&
				link.op >= 0x91 && link.op <= 0x94 && advance(link.pc, link.size) == jump.pc &&
				advance(jump.pc, int(link.op&15)) == r.end && !slot.writesLink() &&
				p.regions[r.end] != nil {
				queue = append(queue, arrival{to, r.end})
			}
		}
		next[from] = append(next[from], to)
	})

	// The decoded instruction order and successor order are stable.
	// Breadth first prefers shorter paths when a site exceeds the cap.
	seen := make(map[uint32][]uint32)
	targets := make(map[uint32][]uint32)
	for j := 0; j < len(queue); j++ {
		a := queue[j]
		known := seen[a.pc]
		if len(known) >= maxReturnTargets || slices.Contains(known, a.continuation) {
			continue
		}
		seen[a.pc] = append(known, a.continuation)
		r := p.regions[a.pc]
		if r.exit != (operands{}) {
			continue
		}
		ops := r.ops
		ret := r.linkReturn()
		if ret {
			// JMP samples R11 *before* its slot, even if the slot
			// increments R11 or loads a different continuation.
			ops = ops[:len(ops)-1]
		}
		if slices.ContainsFunc(ops, nativeOp.writesLink) {
			continue
		}
		if ret {
			targets[a.pc] = append(targets[a.pc], a.continuation)
			continue
		}
		for _, to := range next[a.pc] {
			queue = append(queue, arrival{to, a.continuation})
		}
	}
	for _, pcs := range targets {
		slices.Sort(pcs)
	}
	return targets
}

// linkReturns adds only ordinary same-function links. Region planning
// excludes hooks. Leave bulk entries to their dispatch helpers. The
// dynamic prefetch guard in emitEdges compares the actual pre-slot target
// and requires full successor credit after all slot effects. Every miss
// still publishes state and exits with the original computed address.
func (p *Program) linkReturns(targets map[uint32][]uint32) int {
	count := 0
	for pc, pcs := range targets {
		r := p.regions[pc]
		if !r.linkReturn() {
			continue
		}
		for _, target := range pcs {
			to := p.regions[target]
			if pc>>16 != target>>16 || to == nil || p.group(pc) != p.group(target) ||
				to.ops[0].plotLoop || to.ops[0].fillLoop || len(r.edges) >= maxReturnTargets ||
				slices.ContainsFunc(r.edges, func(e regionEdge) bool { return e.target == target }) {
				continue
			}
			r.edges = append(r.edges, regionEdge{target: target, count: to.count})
			to.linked = true
			count++
		}
	}
	p.Report.DirectEdges += count
	return count
}
