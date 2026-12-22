package promote

import (
	pricing "github.com/DerrickGold/snesrecomp-go/internal/ir/cost"
	"slices"
)

// A loop is taken to run this often, and no nest counts more than maxNest deep.
const (
	loopRuns = 8.0
	maxNest  = 4
)

// times counts runs by what starts them: the code before the main loop, one
// pass of that loop, one interrupt, or a pointer nobody knows more about.
type times [4]float64

const (
	atStart = iota
	inLoop
	onInterrupt
	byPointer
)

func (t times) scaled(by float64) times {
	for i := range t {
		t[i] *= by
	}
	return t
}

func (t times) plus(o times) times {
	for i := range t {
		t[i] += o[i]
	}
	return t
}

// total makes one number of them to compare routines. What runs again and
// again counts as a loop does against what runs once.
func (t times) total() float64 {
	return t[atStart] + t[byPointer] + (t[inLoop]+t[onInterrupt])*loopRuns
}

// way is how a routine gets to another one.
type way struct {
	to    int // in Program.order
	block int
	part  float64 // of the runs of the block
	jump  bool
}

// weigh estimates how often each routine runs, and each of its blocks within
// one run. It only knows the program: a loop runs its blocks eight times, and
// a routine as often as all places that enter it together. A place that can go
// to several routines goes to each a fair share of the times. A loop without a
// way out is the main loop, and one pass of it is the unit for what is inside.
func (p *Program) weigh() (runs []times, within [][]float64, ways [][]way) {
	t := &tracer{Program: p, queued: map[*routine]bool{}, unnamed: map[*routine]bool{}, pointers: map[pointerSet]*routine{},
		nowhere: &routine{Unit: &Unit{}}}
	id := make(map[*routine]int, len(p.order))
	for i, r := range p.order {
		id[r] = i
	}
	n := len(p.order)
	ways, within = make([][]way, n), make([][]float64, n)
	entered, endless := make([]bool, n), make([][]bool, n)
	for i, r := range p.order {
		within[i], endless[i] = r.nest()
		if !r.entered() {
			continue
		}
		for b := range r.Blocks {
			var to []int
			t.targets(&r.Blocks[b], func(next *routine) {
				if k, ok := id[next]; ok && !slices.Contains(to, k) {
					to = append(to, k)
				}
			})
			for _, next := range r.Blocks[b].Next {
				if next.Piece == nil {
					continue
				}
				if k, ok := id[next.Piece]; ok && !slices.Contains(to, k) {
					to = append(to, k)
				}
			}
			_, call := r.Blocks[b].call()
			for _, k := range to {
				ways[i] = append(ways[i], way{k, b, within[i][b] / float64(len(to)), !call})
				entered[k] = true
			}
		}
	}
	// Routines that enter each other in a circle are one loop. The order of
	// these groups has every caller before what it calls. Going back to the
	// reset routine is a new start, or the whole game would be one circle.
	again := func(e way) bool { return p.order[e.to].Reset }
	group, members := components(n, func(i int, visit func(int)) {
		for _, e := range ways[i] {
			if !again(e) {
				visit(e.to)
			}
		}
	})
	runs = make([]times, n)
	for i, r := range p.order {
		switch {
		case !r.entered():
		case r.Vector && !r.Reset:
			runs[i][onInterrupt] = 1
		case r.Reset:
			// The processor starts with both widths at eight bits. At any
			// other the program starts itself again.
			if r.Key.M&r.Key.X != 0 {
				runs[i][atStart] = 1
			}
		case !entered[i]: // maybe the port's own C
			runs[i][byPointer] = 1
		}
	}
	for g := len(members) - 1; g >= 0; g-- {
		list := members[g]
		if len(list) > 1 || slices.ContainsFunc(ways[list[0]], func(e way) bool { return e.to == list[0] && !again(e) }) {
			var total times
			leaves := false
			for _, i := range list {
				total = total.plus(runs[i])
				for b := range p.order[i].Blocks {
					leaves = leaves || p.order[i].ends(b)
				}
				for _, e := range ways[i] {
					leaves = leaves || e.jump && group[e.to] != g
				}
			}
			if leaves {
				total = total.scaled(loopRuns)
			} else {
				total[atStart], total[inLoop] = 0, total[atStart]+total[inLoop]
			}
			for _, i := range list {
				runs[i] = total
			}
		}
		for _, i := range list {
			for _, e := range ways[i] {
				if group[e.to] == g || again(e) {
					continue
				}
				from := runs[i].scaled(e.part)
				if endless[i][e.block] {
					from[atStart], from[inLoop] = 0, (from[atStart]+from[inLoop])/loopRuns
				}
				runs[e.to] = runs[e.to].plus(from)
			}
		}
	}
	return runs, within, ways
}

// entered says that the trace found a way into the routine. Shared parts are
// only made for routines that have one.
func (r *routine) entered() bool { return r.assume.seen || r.piece != 0 }

// ends says that a block ends the routine in a return.
func (r *routine) ends(i int) bool {
	_, ok := r.Blocks[i].ret()
	return ok
}

// nest returns how often each block runs in one run of the routine, from the
// depth of its loops, and which blocks are in a loop that nothing leaves.
func (r *routine) nest() (out []float64, endless []bool) {
	out, endless = make([]float64, len(r.Blocks)), make([]bool, len(r.Blocks))
	for i := range out {
		out[i] = 1
	}
	var inside func(blocks []int, depth int)
	inside = func(blocks []int, depth int) {
		at := make(map[int]int, len(blocks))
		for k, b := range blocks {
			at[b] = k
		}
		next := func(k int, visit func(int)) {
			for _, to := range r.Blocks[blocks[k]].Next {
				if j, ok := at[to.Target]; ok {
					visit(j)
				}
			}
		}
		_, members := components(len(blocks), next)
		for _, list := range members {
			self := false
			next(list[0], func(j int) { self = self || j == list[0] })
			if len(list) == 1 && !self {
				continue
			}
			// The block that the rest of the routine enters is the head. What
			// still goes round without it is a loop inside.
			loop := make([]int, len(list))
			for k, j := range list {
				loop[k] = blocks[j]
				out[blocks[j]] *= loopRuns
			}
			slices.Sort(loop)
			if depth == 1 && !slices.ContainsFunc(loop, func(b int) bool {
				next := r.Blocks[b].Next
				return len(next) == 0 || slices.ContainsFunc(next, func(to Edge) bool {
					_, stays := slices.BinarySearch(loop, to.Target)
					return !stays
				})
			}) {
				for _, b := range loop {
					endless[b] = true
				}
			}
			head := loop[0]
			for _, b := range blocks {
				if slices.Contains(loop, b) {
					continue
				}
				for _, to := range r.Blocks[b].Next {
					if slices.Contains(loop, to.Target) {
						head = to.Target
					}
				}
			}
			if depth < maxNest && len(loop) > 1 {
				inside(slices.DeleteFunc(loop, func(b int) bool { return b == head }), depth+1)
			}
		}
	}
	all := make([]int, len(r.Blocks))
	for i := range all {
		all[i] = i
	}
	inside(all, 1)
	return out, endless
}

// components finds the groups of nodes that reach each other. A group comes
// before every group that enters it.
func components(n int, next func(node int, visit func(int))) (group []int, members [][]int) {
	group = make([]int, n)
	order, low, stack, count := make([]int, n), make([]int, n), []int(nil), 0
	for i := range group {
		group[i] = -1
	}
	var walk func(int)
	walk = func(v int) {
		count++
		order[v], low[v] = count, count
		stack = append(stack, v)
		next(v, func(w int) {
			if order[w] == 0 {
				walk(w)
				low[v] = min(low[v], low[w])
			} else if group[w] < 0 {
				low[v] = min(low[v], order[w])
			}
		})
		if low[v] != order[v] {
			return
		}
		at := slices.Index(stack, v)
		for _, w := range stack[at:] {
			group[w] = len(members)
		}
		members = append(members, slices.Clone(stack[at:]))
		stack = stack[:at]
	}
	for v := range n {
		if order[v] == 0 {
			walk(v)
		}
	}
	return group, members
}

// average is the mean of the weights of its blocks over its instructions.
func (r *routine) average(within []float64) float64 {
	var work pricing.WeightedWork
	for i := range r.Blocks {
		work.Add(len(r.Blocks[i].Code), within[i])
	}
	return work.Density()
}
