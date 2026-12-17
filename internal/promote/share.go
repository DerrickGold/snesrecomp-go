package promote

import (
	"fmt"
	"slices"
)

// minPiece is the size below which shared code is copied instead: about what
// entering it would cost. A call counts for several instructions.
const (
	minPiece   = 8
	callWeight = 3
)

// The decoder repeats a block in every routine that can reach it. Sharing
// gives each block one promoted form. Blocks with the same content, the same
// stack depth and the same future are one node of a program-wide graph. The
// graph is then cut where code starts to belong to more than one routine, and
// each part becomes one C function: a routine's own part, or a piece that
// several of them end in.
//
// A cut never goes through a loop. The parts form an acyclic graph, so a
// chain of them needs a bounded C stack even where the compiler does not turn
// the last call into a jump.
type sharer struct {
	*Program
	node  map[*routine][]int // of each block, or -1
	home  []blockRef         // one block of each node
	start []facts            // what holds at the node, whoever runs it
	enter []*routine         // the routine whose entry the node is
	twin  []uint8            // see Block.Twin

	loop   []int  // strongly connected component of each node, sinks first
	head   []bool // components where a part starts
	copied []bool // heads too small to share

	pieces map[int]*routine
	work   []*routine
}

type blockRef struct {
	r *routine
	i int
}

// share replaces the units of p.order by their own parts and appends the
// pieces. It needs the trace, and a survey of every unit.
func (p *Program) share() {
	s := &sharer{Program: p, node: map[*routine][]int{}, pieces: map[int]*routine{}}
	var rs []*routine
	for _, r := range p.order {
		if r.Opaque == "" && len(r.Blocks) > 0 && r.stop[r.Entry] == "" {
			rs = append(rs, r)
		}
	}
	s.identify(rs)
	s.components()
	s.heads()
	units := make([]*Unit, len(rs))
	for n, r := range rs {
		at := s.start[s.node[r][r.Entry]]
		// Other routines can run into this entry with bases of their own. An
		// unknown base is worth a check. Without one the body could use work
		// RAM only through the bus.
		r.start = entryFacts(assumption{seen: true, db: at.db, d: at.d}, r.Blocks[r.Entry].M, r.Blocks[r.Entry].X)
		units[n] = s.part(r, r.Entry)
	}
	for len(s.work) > 0 {
		t := s.work[0]
		s.work = s.work[1:]
		from := s.home[t.piece-1]
		u := s.part(from.r, from.i)
		u.Key, u.Name = t.Key, from.r.Name
		t.Unit = u
		p.order = append(p.order, t)
	}
	for n, r := range rs {
		u := units[n]
		u.Key, u.Name, u.Hooked, u.Vector, u.Reset = r.Key, r.Name, r.Hooked, r.Vector, r.Reset
		r.Unit = u
	}
}

func entryFacts(a assumption, m, x uint8) facts {
	f := facts{seen: true, db: a.db, d: a.d, entryDB: true, entryD: true, carry: -1}
	if f.db.kind == baseAny {
		f.db.kind = baseLow
	}
	if f.d.kind == baseAny {
		f.d.kind = baseLow
	}
	f.widen(m, x)
	return f
}

// identify numbers the nodes: first by content, then split until blocks that
// share a number also share the numbers of everything behind them.
func (s *sharer) identify(rs []*routine) {
	var blocks []blockRef
	for _, r := range rs {
		ids := make([]int, len(r.Blocks))
		for i := range ids {
			ids[i] = -1
			if r.in[i].seen {
				ids[i] = len(blocks)
				blocks = append(blocks, blockRef{r, i})
			}
		}
		s.node[r] = ids
	}
	assign := func(key func(b blockRef, text []byte) []byte) ([]int, int) {
		seen := map[string]int{}
		out := make([]int, len(blocks))
		var text []byte
		for n, b := range blocks {
			text = key(b, text[:0])
			id, ok := seen[string(text)]
			if !ok {
				id = len(seen)
				seen[string(text)] = id
			}
			out[n] = id
		}
		return out, len(seen)
	}
	class, count := assign(content)
	for {
		next, n := assign(func(b blockRef, text []byte) []byte {
			text = fmt.Append(text, class[s.node[b.r][b.i]])
			b.behind(func(target int) {
				text = fmt.Append(text, " ", class[s.node[b.r][target]])
			})
			return text
		})
		class = next
		if n == count {
			break
		}
		count = n
	}
	s.home = make([]blockRef, count)
	s.start = make([]facts, count)
	s.enter = make([]*routine, count)
	for n := len(blocks) - 1; n >= 0; n-- {
		s.home[class[n]] = blocks[n]
	}
	s.number()
	for n, b := range blocks {
		f := b.r.in[b.i].coarse(b.r.Blocks[b.i].M)
		if old := s.start[class[n]]; old.seen {
			f = old.join(f)
		}
		s.start[class[n]] = f
	}
	for _, r := range rs {
		for i, n := range s.node[r] {
			if n >= 0 {
				s.node[r][i] = class[n]
			}
		}
		s.enter[s.node[r][r.Entry]] = r
		r.labels = map[uint32]Resume{}
		for i, n := range s.node[r] {
			if n >= 0 {
				// Blocks of one node are interchangeable.
				b := &r.Blocks[i]
				code := resume(b.PC, b.Label, s.twin[n])
				r.labels[code] = Resume{code, b.PC, b.Label, b.Context}
			}
		}
	}
}

// number gives the nodes at one PC their twin numbers, by the status bytes
// the decoder saw on the stack. Those are the same for every continuation of a
// call, and its record has room for one number.
func (s *sharer) number() {
	s.twin = make([]uint8, len(s.home))
	contexts := map[uint32][]uint64{}
	for n, at := range s.home {
		b := &at.r.Blocks[at.i]
		k := slices.Index(contexts[b.PC], b.Context)
		if k < 0 {
			k = len(contexts[b.PC])
			contexts[b.PC] = append(contexts[b.PC], b.Context)
		}
		s.twin[n] = uint8(k)
	}
}

// behind visits the blocks of the same routine that can follow.
func (b blockRef) behind(visit func(target int)) {
	if b.r.stop[b.i] != "" {
		return
	}
	for _, to := range b.r.Blocks[b.i].Next {
		if to.Target >= 0 && b.r.in[to.Target].seen {
			visit(to.Target)
		}
	}
}

// content describes one block without its surroundings.
func content(at blockRef, text []byte) []byte {
	b := &at.r.Blocks[at.i]
	text = fmt.Appendf(text, "%x %d%d %x %d %x %d %q", b.PC, b.M<<1|b.X, b.Label, b.Context, len(b.Code), b.last().PC, at.r.in[at.i].depth, at.r.stop[at.i])
	if in := &at.r.in[at.i]; in.free || in.decimal {
		text = fmt.Appendf(text, " %v %d %v", in.free, in.home, in.decimal)
	}
	if at.r.Hooked && at.i == at.r.Entry {
		// Only this routine stands behind its hook's predicate.
		text = fmt.Appendf(text, " hooked")
	}
	if at.r.stop[at.i] != "" {
		return text
	}
	text = fmt.Appendf(text, " %x %x %q %v %v %v", b.Indirect, b.Operand, b.Poll, b.Yields, b.Dispatch, b.Next0())
	if b.Table != nil {
		text = fmt.Appendf(text, " %v", *b.Table)
	}
	if b.needsFrame() || at.r.host[at.i] == hostAlways {
		// These can report the position, which depends on the routine.
		text = fmt.Appendf(text, " at %x", b.Lead)
	}
	return fmt.Appendf(text, " in %x", at.r.bank())
}

// Next0 is the block's edges without their positions in one unit.
func (b *Block) Next0() []Edge {
	out := slices.Clone(b.Next)
	for i := range out {
		out[i].Target = min(out[i].Target, 0)
	}
	return out
}

// components finds the loops of the graph, numbered so that control only ever
// moves to a lower number.
func (s *sharer) components() {
	n := len(s.home)
	s.loop = make([]int, n)
	index, low, on := make([]int, n), make([]int, n), make([]bool, n)
	var stack []int
	next, count := 0, 0
	var visit func(v int)
	visit = func(v int) {
		next++
		index[v], low[v] = next, next
		stack = append(stack, v)
		on[v] = true
		b := s.home[v]
		b.behind(func(target int) {
			w := s.node[b.r][target]
			if index[w] == 0 {
				visit(w)
				low[v] = min(low[v], low[w])
			} else if on[w] {
				low[v] = min(low[v], index[w])
			}
		})
		if low[v] != index[v] {
			return
		}
		for {
			w := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			on[w] = false
			s.loop[w] = count
			if w == v {
				break
			}
		}
		count++
	}
	for v := range n {
		if index[v] == 0 {
			visit(v)
		}
	}
	s.head, s.copied = make([]bool, count), make([]bool, count)
}

// heads starts a part at every routine and wherever two parts meet, then
// gives up the small ones.
func (s *sharer) heads() {
	count := len(s.head)
	members := make([][]int, count)
	for v, c := range s.loop {
		members[c] = append(members[c], v)
		if s.enter[v] != nil {
			s.head[c] = true
		}
	}
	part := make([]int, count)
	for c := range part {
		part[c] = -1
	}
	leaving := func(c int, visit func(d int)) {
		for _, v := range members[c] {
			b := s.home[v]
			b.behind(func(target int) {
				if d := s.loop[s.node[b.r][target]]; d != c {
					visit(d)
				}
			})
		}
	}
	for c := count - 1; c >= 0; c-- {
		if s.head[c] {
			part[c] = c
		}
		leaving(c, func(d int) {
			if part[d] < 0 {
				part[d] = part[c]
			} else if part[d] != part[c] {
				s.head[d] = true
			}
		})
	}
	weight := make([]int, count)
	for c := range count { // sinks first
		for _, v := range members[c] {
			b := s.home[v]
			if b.r.stop[b.i] != "" {
				weight[part[c]]++
				continue
			}
			weight[part[c]] += len(b.r.Blocks[b.i].Code)
			if _, ok := b.r.Blocks[b.i].call(); ok {
				weight[part[c]] += callWeight
			}
		}
		leaving(c, func(d int) {
			if s.copied[d] {
				weight[part[c]] += weight[d]
			}
		})
		// Every member of a part has a lower number than its head.
		if s.head[c] {
			s.copied[c] = weight[c] < minPiece
		}
	}
}

// part collects the blocks one C function owns, starting at a block of r.
func (s *sharer) part(r *routine, from int) *Unit {
	ids := s.node[r]
	home := s.loop[ids[from]]
	keep := map[int]bool{}
	outside := func(target int) bool {
		c := s.loop[ids[target]]
		return c != home && s.head[c] && !s.copied[c]
	}
	var include func(i int)
	include = func(i int) {
		if keep[i] {
			return
		}
		keep[i] = true
		blockRef{r, i}.behind(func(target int) {
			if !outside(target) {
				include(target)
			}
		})
	}
	include(from)
	order := make([]int, 0, len(keep))
	for i := range r.Blocks {
		if keep[i] {
			order = append(order, i)
		}
	}
	u := &Unit{}
	for _, i := range order {
		if i == from {
			u.Entry = len(u.Blocks)
		}
		b := r.Blocks[i]
		b.Twin = s.twin[ids[i]]
		b.Barrier = r.stop[i]
		b.Next = slices.Clone(b.Next)
		for e := range b.Next {
			to := &b.Next[e]
			if to.Target >= 0 && ids[to.Target] >= 0 {
				to.Twin = s.twin[ids[to.Target]]
			}
			switch {
			case to.Target < 0:
			case b.Barrier != "" || !r.in[to.Target].seen:
				to.Target = -1
			case outside(to.Target):
				to.Piece = s.reach(ids[to.Target])
				to.Target = -1
			default:
				to.Target, _ = slices.BinarySearch(order, to.Target)
			}
		}
		u.Blocks = append(u.Blocks, b)
	}
	return u
}

// reach names the function that starts at a node.
func (s *sharer) reach(n int) *routine {
	if r := s.enter[n]; r != nil {
		return r
	}
	t := s.pieces[n]
	if t == nil {
		b := s.home[n]
		key := b.r.Key
		at := &b.r.Blocks[b.i]
		key.Address, key.M, key.X = at.PC, at.M, at.X
		t = &routine{Unit: &Unit{Key: key}, piece: n + 1, start: s.start[n], assume: assumption{seen: true, fast: b.r.assume.fast}}
		s.pieces[n] = t
		s.work = append(s.work, t)
	}
	return t
}

// coarse gives up what rarely decides anything, so that a slightly weaker
// fact on one path does not keep it out of a shared piece.
func (f facts) coarse(m uint8) facts {
	f.normalize(m)
	for _, n := range []*num{&f.a, &f.lo, &f.hi, &f.x, &f.y} {
		limit := uint32(1)
		for limit <= n.max {
			limit <<= 1
		}
		*n = num{max: limit - 1, rem: n.rem & 1, bits: min(n.bits, 1)}
		if n.bits == 0 {
			n.rem = 0
		}
	}
	f.carry, f.pushed = -1, nil
	f.forget()
	return f
}

// normalize drops the accumulator facts of the other width.
func (f *facts) normalize(m uint8) {
	if m == 0 {
		f.lo, f.hi = below(1), below(1)
	} else {
		f.a = below(2)
	}
}

// under reports that a body compiled for start can continue from f.
func (f facts) under(start facts, m uint8) bool {
	f.normalize(m)
	f.carry = -1
	j := start.join(f)
	return f.sameMode(&start) && j.equal(start)
}
