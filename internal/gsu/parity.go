package gsu

import (
	"fmt"
	"math/bits"
	"slices"
	"strings"
)

// Even RAM words. A word access at an even address has both byte lanes in
// guest order, so the host can use one halfword access instead of two byte
// lanes. The proof tracks only the parity of register values: each value
// is a sum over GF(2) of the parities of R0-R14 at body entry (bits 0-14,
// "entry symbols") and of unknown intermediate values (bits 16-62, "fresh
// symbols"), plus a constant. R2+R2 is therefore even even when R2 is
// unknown. A fact is a sum of entry registers known to be even, such as
// R7 or R3^R4. Facts hold on every path into a native body: the dispatch
// entry tests them, and every direct jump must prove them from its
// source's own facts. Nothing is assumed across a grant boundary or from
// the CPU, and no game address is involved.
type parityForm struct {
	sym uint64
	one bool
	top bool // no symbol left: unknown, never cancels and never clean
}

const entrySymbols = 0x7fff

type parityState struct {
	reg   [16]parityForm
	latch parityForm
	fresh int
}

func entryParity() parityState {
	var s parityState
	for k := range 15 {
		s.reg[k] = parityForm{sym: 1 << k}
	}
	s.latch = s.newSymbol() // unknown unmasked RAM address at entry
	return s
}

// Symbols are numbered upward along a path, so a meet can always choose
// one that neither predecessor uses. When they run out, the value is top:
// two tops must never cancel, unlike two copies of one symbol.
func (s *parityState) newSymbol() parityForm {
	if s.fresh >= 47 {
		return parityForm{top: true}
	}
	s.fresh++
	return parityForm{sym: 1 << (15 + s.fresh)}
}

func (f parityForm) plus(g parityForm) parityForm {
	return parityForm{sym: f.sym ^ g.sym, one: f.one != g.one, top: f.top || g.top}
}

func (f parityForm) flip(odd bool) parityForm {
	return parityForm{sym: f.sym, one: f.one != odd, top: f.top}
}

// clean reports a value proven even wherever the facts hold.
func (f parityForm) clean(facts paritySpace) bool {
	v, ok := f.requires()
	return ok && facts.has(v)
}

// apply updates the forms for every register op can write. Any write not
// recognized as affine in GF(2) receives a fresh symbol.
func (s *parityState) apply(o nativeOp) {
	op, n := o.op, o.op&15
	set := func(r byte, f parityForm) {
		if r != 15 {
			s.reg[r] = f
		}
	}
	unknown := func(r byte) { set(r, s.newSymbol()) }
	if o.src == 15 || n == 15 {
		// Each read of R15 sees its own instruction address.
		s.reg[15] = s.newSymbol()
	}
	src, reg := s.reg[o.src], s.reg[n]
	immediate := op >= 0xa0 && op <= 0xaf || op >= 0xf0
	switch {
	case o.q15:
		unknown(0)
		unknown(byte(o.dest))
	case op == 0x3c:
		set(12, s.reg[12].flip(true))
	case op == 0x4c && o.alt&1 == 0:
		set(1, s.reg[1].flip(true)) // PLOT advances R1
	case op == 0x4c:
		unknown(o.dst)
	case op >= 0xd0 && op <= 0xde || op >= 0xe0 && op <= 0xee:
		delta := o.delta
		if delta == 0 {
			delta = 1 // INC/DEC R14 are never merged
		}
		set(n, reg.flip(delta&1 != 0))
	case immediate && o.alt == 0:
		set(n, parityForm{one: o.literal&1 != 0})
	case immediate && o.alt != 2:
		unknown(n) // LMS and LM load
	case immediate:
		// SMS and SM only store.
	case op >= 0x10 && op <= 0x1f && o.with:
		set(n, src)
	case op >= 0xb0 && op <= 0xbf && o.with:
		set(o.dst, reg)
	case op >= 0x50 && op <= 0x6f && o.alt == 0:
		set(o.dst, src.plus(reg)) // ADD and SUB: x - y has the parity of x + y
	case op >= 0x50 && op <= 0x6f && o.alt == 2:
		set(o.dst, src.flip(n&1 != 0))
	case op >= 0x60 && op <= 0x6f && o.alt == 3:
		// CMP writes no register.
	case op == 0x4f:
		set(o.dst, src.flip(true))
	case op >= 0x71 && op <= 0x7f && o.alt == 2: // AND #n
		if n&1 == 0 {
			set(o.dst, parityForm{})
		} else {
			set(o.dst, src)
		}
	case op >= 0x71 && op <= 0x7f && o.alt == 3: // BIC #n
		if n&1 != 0 {
			set(o.dst, parityForm{})
		} else {
			set(o.dst, src)
		}
	case op >= 0xc1 && op <= 0xcf && o.alt == 1: // XOR Rn
		set(o.dst, src.plus(reg))
	case op >= 0xc1 && op <= 0xcf && o.alt == 2: // OR #n
		if n&1 != 0 {
			set(o.dst, parityForm{one: true})
		} else {
			set(o.dst, src)
		}
	case op >= 0xc1 && op <= 0xcf && o.alt == 3: // XOR #n
		set(o.dst, src.flip(n&1 != 0))
	case op >= 0x91 && op <= 0x94:
		// A slot sees the preceding transfer's target as R15. A
		// sequential PC here can reverse the parity of the link.
		if o.slot {
			unknown(11)
		} else {
			set(11, parityForm{one: (o.pc+1+uint32(n))&1 != 0})
		}
	default:
		if op == 0x9f && o.alt&1 != 0 {
			unknown(4) // LMULT
		}
		for m := o.registerWrites(); m != 0; m &= m - 1 {
			unknown(byte(bits.TrailingZeros16(m)))
		}
	}
}

// access returns the address form of a register-addressed RAM word
// access that could use the even form. Literal, paired and byte accesses
// keep their existing lowering.
func (s *parityState) access(o nativeOp) (parityForm, bool) {
	a := o.ram
	if a.pair != 0 || a.copied || a.copyPair {
		return parityForm{}, false
	}
	switch op := o.op; {
	case op >= 0x30 && op <= 0x3b || op >= 0x40 && op <= 0x4b:
		return s.reg[op&15], o.alt&1 == 0
	case op == 0x90:
		return s.latch, !a.fixed
	}
	return parityForm{}, false
}

// latchAfter records the unmasked transfer address left by a RAM access.
func (s *parityState) latchAfter(o nativeOp) {
	switch op := o.op; {
	case op >= 0x30 && op <= 0x3b || op >= 0x40 && op <= 0x4b:
		s.latch = s.reg[op&15]
	case (op >= 0xa0 && op <= 0xaf || op >= 0xf0) && o.alt != 0:
		a := o.access()
		s.latch = parityForm{one: a.offset&1 != 0}
	}
}

type parityAccess struct {
	block, op int
	form      parityForm
}

// walk runs ops in order from state s, recording candidate accesses.
func (s *parityState) walk(ops []nativeOp, block int, out *[]parityAccess) {
	for j, o := range ops {
		if f, ok := s.access(o); ok {
			*out = append(*out, parityAccess{block, j, f})
		}
		s.latchAfter(o)
		s.apply(o)
	}
}

// Join two incoming states. A register keeps its form only if both
// predecessors agree. Otherwise it becomes a new unknown.
func (s *parityState) meet(t parityState) {
	s.fresh = max(s.fresh, t.fresh)
	for k := range s.reg {
		if s.reg[k] != t.reg[k] || s.reg[k].top {
			s.reg[k] = s.newSymbol()
		}
	}
	if s.latch != t.latch || s.latch.top {
		s.latch = s.newSymbol()
	}
}

// requires returns the sum of entry registers that has the parity of f, or
// false if no entry fact can make f even (an odd constant or a fresh symbol).
func (f parityForm) requires() (uint16, bool) {
	if f.top || f.one || f.sym&^entrySymbols != 0 {
		return 0, false
	}
	return uint16(f.sym), true
}

// A loop tail is a forward graph of private block copies ending in LOOP.
// Analyze one pass from symbolic entry values. For a full cycle the same
// pass repeats, so only facts that the pass maps back onto themselves
// survive. Every block of a tail runs inside one generated C call.
type parityTail struct {
	accesses []parityAccess
	exit     parityState // at the LOOP, entry symbols = tail (or iteration) entry
	cycle    bool
}

func analyzeTail(t *loopTail) *parityTail {
	in := make(map[uint32]*parityState)
	pt := &parityTail{cycle: t.blocks[0].ops[0].pc == t.head}
	start := entryParity()
	in[t.blocks[0].ops[0].pc] = &start
	for i, b := range t.blocks {
		s := in[b.ops[0].pc]
		if s == nil {
			return nil // unreachable block: leave the whole tail alone
		}
		state := *s
		state.walk(b.ops, i, &pt.accesses)
		if i == len(t.blocks)-1 {
			pt.exit = state
			break
		}
		for _, e := range b.edges {
			if prior := in[e.target]; prior != nil {
				prior.meet(state)
			} else {
				copied := state
				in[e.target] = &copied
			}
		}
	}
	return pt
}

// A set of facts, kept as a GF(2) basis with distinct leading bits.
type paritySpace []uint16

func (b paritySpace) reduce(v uint16) uint16 {
	for _, e := range b {
		if v&(1<<(15-bits.LeadingZeros16(e))) != 0 {
			v ^= e
		}
	}
	return v
}

func (b paritySpace) has(v uint16) bool { return b.reduce(v) == 0 }

func (b *paritySpace) add(v uint16) bool {
	v = b.reduce(v)
	if v == 0 {
		return false
	}
	// Keep the basis reduced: no other element has v's leading bit.
	lead := uint16(1) << (15 - bits.LeadingZeros16(v))
	for i, e := range *b {
		if e&lead != 0 {
			(*b)[i] ^= v
		}
	}
	*b = append(*b, v)
	slices.Sort(*b)
	return true
}

// sum is the form of a fact about the next body's entry registers,
// evaluated in this state.
func (s *parityState) sum(fact uint16) parityForm {
	var f parityForm
	for m := fact; m != 0; m &= m - 1 {
		f = f.plus(s.reg[bits.TrailingZeros16(m)])
	}
	return f
}

// invariant keeps a conservative subset of the facts that one full pass
// of a cycle maps back into itself.
func (pt *parityTail) invariant(facts paritySpace) paritySpace {
	if !pt.cycle {
		return facts
	}
	for {
		var next paritySpace
		for _, f := range facts {
			if pt.exit.sum(f).clean(facts) {
				next.add(f)
			}
		}
		if len(next) == len(facts) {
			return facts
		}
		facts = next
	}
}

type parityRegion struct {
	accesses []parityAccess
	exit     parityState
	tail     *parityTail
	facts    paritySpace
	fixed    bool // never assume entry facts: an entry that cannot test them
}

// Loop specializations may clone a block or bypass its incoming edge
// checks. If parity was enabled first, remove its assumptions before
// copying, then replan on the final graph. A previously invalidated
// deferred flag write can safely stay materialized.
func (p *Program) removeRAMParity() bool {
	if p.Report.EvenWordGuards == nil {
		return false
	}
	clearBody := func(r *region) {
		r.evenChecks, r.evenGuard = nil, nil
		for j := range r.ops {
			r.ops[j].ram.even = false
		}
	}
	for _, r := range p.regions {
		clearBody(r)
		if r.tail != nil {
			for _, block := range r.tail.blocks {
				clearBody(block)
			}
		}
	}
	p.Report.EvenWordGuards = nil
	p.Report.EvenWordChecks, p.Report.EvenWordAccesses = 0, 0
	return true
}

// EnableRAMParity lowers register-addressed RAM words to one halfword
// access where the address is provably even. Literal addresses already
// use that form. The even form replaces a call to the byte-lane helper.
// Plan after the other optional specializations.
func (p *Program) EnableRAMParity() {
	if p.Report.EvenWordGuards != nil {
		return
	}
	var pcs []uint32
	for _, i := range p.code {
		if p.regions[i.pc] != nil {
			pcs = append(pcs, i.pc)
		}
	}
	plans := make(map[uint32]*parityRegion, len(pcs))
	for _, pc := range pcs {
		r := p.regions[pc]
		pr := &parityRegion{exit: entryParity()}
		// An incoming prefix can change an immediate into a RAM load
		// and then jump past the literal assignment. Even a constant
		// derived from the skipped prefix is unsafe on that path.
		pr.fixed = r.joinAt != 0
		if !pr.fixed {
			pr.exit.walk(r.ops, -1, &pr.accesses)
		}
		if r.tail != nil {
			pr.tail = analyzeTail(r.tail)
		}
		plans[pc] = pr
	}
	// Other direct jumps into a body carry no proof. Their targets keep
	// the generic forms.
	unproven := func(pc uint32) {
		if pr := plans[pc]; pr != nil {
			pr.fixed = true
		}
	}
	for _, pc := range pcs {
		r := p.regions[pc]
		if r.plotResumeCount != 0 || r.ops[0].plotLoop {
			unproven(r.end)
		}
		if r.mask != nil {
			unproven(r.mask.end)
		}
		if r.stream != nil {
			for _, e := range r.stream.blocks[len(r.stream.blocks)-1].edges {
				unproven(e.target)
			}
		}
		if r.guarded != nil {
			for _, e := range r.guarded.exits {
				unproven(e.target)
			}
		}
		if r.tail != nil && plans[pc].tail == nil {
			unproven(pc)
			unproven(r.tail.head)
		}
		for _, l := range r.joins {
			unproven(l.target)
		}
	}
	// What each body would like to know about its entry registers. Only
	// accesses that can repeat without a dispatch pay for a guard: those
	// in a loop of the body graph or in a loop tail. Straight-line code,
	// such as most stack traffic, keeps its calls.
	inner := loops(p, pcs)
	for pc, pr := range plans {
		var accesses []parityAccess
		if inner[pc] {
			accesses = pr.accesses
		}
		if pr.tail != nil {
			accesses = append(slices.Clip(accesses), pr.tail.accesses...)
		}
		if pr.fixed {
			continue
		}
		for _, a := range accesses {
			if v, ok := a.form.requires(); ok && v != 0 {
				pr.facts.add(v)
			}
		}
	}
	// A tail always leaves by a jump to its head. That jump cannot test
	// anything, so the tail's own entry facts must prove the head's. Ask
	// for what the proof needs first (sets only grow), then drop what it
	// still cannot prove (sets only shrink).
	tails := func(visit func(root, head *parityRegion, t *parityTail)) {
		for _, pc := range pcs {
			if pr := plans[pc]; pr.tail != nil {
				visit(pr, plans[p.regions[pc].tail.head], pr.tail)
			}
		}
	}
	for changed := true; changed; {
		changed = false
		tails(func(root, head *parityRegion, t *parityTail) {
			for _, f := range head.facts {
				if v, ok := t.exit.sum(f).requires(); ok && !root.fixed && root.facts.add(v) {
					changed = true
				}
			}
		})
	}
	// Then drop facts a loop's own edges contradict, such as a pointer
	// that advances by one, and what the tails can no longer prove.
	inLoop := func(pc uint32) bool { return inner[pc] || plans[pc].tail != nil }
	for changed := true; changed; {
		changed = false
		for _, pc := range pcs {
			from := plans[pc]
			if from.fixed || !inLoop(pc) {
				continue
			}
			for _, e := range p.regions[pc].edges {
				to := plans[e.target]
				if to == nil || !inLoop(e.target) {
					continue
				}
				var kept paritySpace
				for _, f := range to.facts {
					if !from.exit.sum(f).flip(true).clean(from.facts) {
						kept.add(f)
					}
				}
				if len(kept) != len(to.facts) {
					to.facts = kept
					changed = true
				}
			}
		}
		tails(func(root, head *parityRegion, t *parityTail) {
			var kept paritySpace
			for _, f := range head.facts {
				if !root.fixed && t.exit.sum(f).clean(t.invariant(root.facts)) {
					kept.add(f)
				}
			}
			if len(kept) != len(head.facts) {
				head.facts = kept
				changed = true
			}
		})
	}
	// Every other direct jump into a body with facts either proves them
	// from its source's facts and body, or tests the values it carries.
	// A failed test takes the same path as an insufficient budget.
	proves := func(from uint32, f uint16) bool {
		pr := plans[from]
		if pr.fixed {
			// Constants the whole body establishes. A prefix join
			// skips the start of the body, so it supplies nothing.
			return p.regions[from].joinAt == 0 && pr.exit.sum(f).clean(nil)
		}
		return pr.exit.sum(f).clean(pr.facts)
	}
	report := &p.Report
	report.EvenWordGuards = []uint32{}
	for _, pc := range pcs {
		r := p.regions[pc]
		for _, e := range r.edges {
			to := plans[e.target]
			if to == nil {
				continue
			}
			var check paritySpace
			for _, f := range to.facts {
				if !proves(pc, f) {
					check.add(f)
				}
			}
			if len(check) != 0 {
				if r.evenChecks == nil {
					r.evenChecks = make(map[uint32]paritySpace)
				}
				r.evenChecks[e.target] = check
				report.EvenWordChecks++
			}
		}
	}
	for _, pc := range pcs {
		r, pr := p.regions[pc], plans[pc]
		// A newly guarded edge can now exit before a remote flag kill.
		// Recheck these proofs after all guards have been installed.
		for j := range r.edges {
			e := &r.edges[j]
			if !e.skipFlags || e.killCredit <= e.count ||
				p.regions[e.target].killBudget(p.regions, r.late, 4) != 0 {
				continue
			}
			e.skipFlags, e.killCredit = false, 0
			report.DeferredFlagEdges--
			if r.pairedBranch {
				r.pairedBranch = false
				report.PairedBranches--
			}
		}
		mark := func(ops []nativeOp, a parityAccess, facts paritySpace) {
			if a.form.clean(facts) {
				ops[a.op].ram.even = true
				report.EvenWordAccesses++
			}
		}
		if inner[pc] {
			for _, a := range pr.accesses {
				mark(r.ops, a, pr.facts)
			}
		}
		if pr.tail != nil {
			inner := pr.tail.invariant(pr.facts)
			for _, a := range pr.tail.accesses {
				mark(r.tail.blocks[a.block].ops, a, inner)
			}
		}
		r.evenGuard = pr.facts
		if len(r.evenGuard) != 0 {
			report.EvenWordGuards = append(report.EvenWordGuards, pc)
		}
	}
}

// loops finds the bodies on a cycle of the body graph. A return edge
// would merge every caller with its callees, so calls are modeled as
// their continuation instead: a loop that calls a routine still forms
// a cycle, while the routine itself is a loop only on its own.
func loops(p *Program, pcs []uint32) map[uint32]bool {
	var edges []graphEdge
	for _, pc := range pcs {
		r := p.regions[pc]
		if r.linkReturn() {
			continue
		}
		for _, e := range r.edges {
			edges = append(edges, graphEdge{from: pc, to: e.target})
		}
		if r.tail != nil {
			edges = append(edges, graphEdge{from: pc, to: r.tail.head})
		}
		if n := len(r.ops); r.delayed && n >= 3 && p.regions[r.end] != nil {
			link, jump := r.ops[n-3], r.ops[n-2]
			if link.op >= 0x91 && link.op <= 0x94 && (jump.op == 0xff || jump.op == 0xaf) && jump.alt == 0 &&
				advance(jump.pc, int(link.op&15)) == r.end {
				edges = append(edges, graphEdge{from: pc, to: r.end})
			}
		}
	}
	return onCycle(pcs, edges)
}

// evenTest is a C condition that the facts hold, reading register k
// from value(k).
func evenTest(facts paritySpace, value func(int) string) string {
	var terms []string
	for _, f := range facts {
		var sum []string
		for m := f; m != 0; m &= m - 1 {
			sum = append(sum, value(bits.TrailingZeros16(m)))
		}
		term := strings.Join(sum, " ^ ")
		if len(sum) > 1 && len(facts) > 1 {
			term = "(" + term + ")"
		}
		terms = append(terms, term)
	}
	return fmt.Sprintf("!((%s) & 1)", strings.Join(terms, " | "))
}

// evenCondition tests the entry facts at a dispatch entry.
func (r *region) evenCondition() string {
	if r == nil || len(r.evenGuard) == 0 {
		return ""
	}
	return " && " + evenTest(r.evenGuard, func(k int) string { return fmt.Sprintf("g->r[%d]", k) })
}

// evenCheck tests a successor's facts on a direct edge, before any
// forwarded value is published. Only R0-R11 are forwarded, and the last
// definition of any other register already wrote the guest register.
func (r *region) evenCheck(target uint32) string {
	check := r.evenChecks[target]
	if len(check) == 0 {
		return ""
	}
	return evenTest(check, func(k int) string {
		if r.outRegs&(1<<k) != 0 {
			return fmt.Sprintf("tmp%d", k)
		}
		return fmt.Sprintf("g->r[%d]", k)
	}) + " && "
}
