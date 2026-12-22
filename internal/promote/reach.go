package promote

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// exits is a set of ways to return: one bit for each pair of widths, from bit
// 0 for an RTS and from bit 4 for an RTL.
type exits uint8

const anyExit exits = 0xff

func returnsAt(mx uint8, long bool) exits {
	if long {
		return 1 << (mx + 4)
	}
	return 1 << mx
}

// behind gives the widths a call can come back with. A JSR expects an RTS and
// a JSL an RTL. Programs also call an RTL routine with PHK and JSR, so the
// other kind counts where the callee has no choice.
func (e exits) behind(long bool) uint8 {
	short, far := uint8(e&0xf), uint8(e>>4)
	if long && far != 0 || short == 0 {
		return far
	}
	return short
}

// assumption is what a body expects of D and DB when it is entered. It comes
// from the callers the program is known to have, and the entry check verifies
// it, so a missed caller costs speed and never correctness.
type assumption struct {
	seen  bool
	db, d base
	// fast says PB can name the mirror of the routine's bank from $80 up,
	// where many programs run because their ROM is faster there.
	fast bool
}

func (a assumption) join(db, d base, fast bool) assumption {
	if !a.seen {
		return assumption{true, db, d, fast}
	}
	return assumption{true, a.db.joinBank(db), a.d.joinPage(d), a.fast || fast}
}

// mirrored says a bank has a mirror eighty banks up or down.
func mirrored(bank uint32) bool { return bank&0x7f < 0x40 }

// bank is what PB holds while the routine runs. One that is entered in both
// mirrors counts as fast: a program leaves the slow one behind as it starts.
// Like the other assumptions, the entry check verifies it for a body that
// depends on it.
func (r *routine) bank() uint32 {
	bank := r.Key.Address >> 16 & 0xff
	if !mirrored(bank) {
		return bank
	}
	if r.assume.fast {
		return bank | 0x80
	}
	return bank & 0x7f
}

// enters is the bank a call or jump to address leaves in PB.
func (r *routine) enters(address uint32, long bool) uint32 {
	if long {
		return address >> 16 & 0xff
	}
	return r.bank()
}

// reach is what the whole-program trace learned about one routine.
type reach struct {
	// live marks the blocks that can run, and pages what is in D there.
	live  []bool
	pages []base
	exits exits
	// waiting lists the callers whose continuations depend on exits.
	waiting []*routine
	// doomed marks blocks from which every path ends in an instruction no
	// finished game runs. Such code is data, or was read at the wrong widths:
	// small sixteen-bit immediates turn into BRK when read as eight.
	doomed []bool
	// pointed marks routines some computed transfer is known or likely to
	// reach.
	pointed bool
	// returns says how the routine can come back, wherever its jumps lead.
	returns returnKinds
}

type returnKinds uint8

const (
	returnsShort returnKinds = 1 << iota
	returnsFar
	returnsAnyhow // through a computed jump or an address it pushed
)

// tracer follows the program from its reset and interrupt vectors, at the
// exact widths and with the bases every known transfer happens with.
//
// The ordinary build has a body for every width an indirect transfer could
// find in the flags, and for code only a misread instruction names. Promoted
// bodies for those would never run. Everything this pass leaves out keeps its
// ordinary body, so a path it misses is slow rather than wrong.
type tracer struct {
	*Program
	work   []*routine
	queued map[*routine]bool
	// unnamed lists the routines only a computed transfer can enter. Any such
	// transfer may enter any of them that has its widths and that it can reach:
	// all but JMP [] and RTL stay in their bank. Each of pointers stands for
	// such a set, with what its routines assume and the widths they return.
	unnamed  map[*routine]bool
	pointers map[pointerSet]*routine
	// sites has the widths each computed transfer first ran with. One that
	// seems to run with others as well does so behind a misread entry, and
	// would spread those widths to everything it can reach.
	sites   map[uint32]uint8
	nowhere *routine
}

type pointerSet struct {
	mx   uint8
	far  bool
	bank byte // of a transfer that stays in it
}

func (t *tracer) set(key pointerSet) *routine {
	r := t.pointers[key]
	if r == nil {
		r = &routine{Unit: &Unit{}}
		t.pointers[key] = r
	}
	return r
}

// computed is the set a block's transfer to an unknown address can enter.
func (t *tracer) computed(r *routine, i int, mx uint8) *routine {
	b := &r.Blocks[i]
	pc := b.last().PC
	if first, ok := t.sites[pc]; ok && first != mx && !t.careful {
		return t.nowhere
	}
	t.sites[pc] = mx
	far := b.Indirect == 0xdc
	if ret, ok := b.ret(); ok {
		far = ret.Long
	} else if b.Barrier == "dispatch" {
		far = true // the unusual forms, which can do anything
	}
	key := pointerSet{mx: mx, far: far}
	if !far {
		key.bank = t.canonical(byte(b.PC >> 16))
	}
	return t.set(key)
}

func (p *Program) trace() {
	p.findDoomed()
	p.findBanked()
	t := &tracer{Program: p, queued: map[*routine]bool{}, unnamed: map[*routine]bool{}, pointers: map[pointerSet]*routine{},
		sites: map[uint32]uint8{}, nowhere: &routine{Unit: &Unit{}}}
	named := map[uint32]bool{}
	for _, r := range p.order {
		for i := range r.Blocks {
			b := &r.Blocks[i]
			t.targets(b, func(to *routine) { named[to.Key.Address] = true })
		}
	}
	for _, r := range p.order {
		if !named[r.Key.Address] && !r.Vector {
			t.unnamed[r] = true
		}
		if r.Reset {
			t.enter(r, base{kind: baseConst}, base{kind: baseConst}, false)
		}
	}
	t.drain()
	page, fast := p.usualPage()
	for _, r := range p.order {
		if r.Vector && !r.Reset {
			t.enter(r, base{kind: baseLow}, page, false)
		} else if r.Host {
			t.enter(r, base{kind: baseLow}, page, fast)
		}
	}
	t.drain()
	// What nothing reached yet may still be behind a pointer: a transfer that
	// names it can be in code that is itself unreachable.
	reached := map[uint32]bool{}
	for _, r := range p.order {
		if r.assume.seen {
			reached[r.Key.Address] = true
		}
	}
	for _, r := range p.order {
		if !reached[r.Key.Address] && !t.unnamed[r] {
			t.unnamed[r] = true
			p.orphans++
		}
	}
	t.drain()
	for _, r := range p.order {
		if !r.assume.seen && r.Opaque == "" {
			r.Opaque = "unreached"
		}
	}
}

// usualPage is the value D has nearly everywhere in what the trace has seen,
// and whether most of that runs from a fast mirror. An interrupt can arrive at
// any point, so D is what its handlers find. The few that arrive elsewhere
// fail the entry check.
func (p *Program) usualPage() (page base, fast bool) {
	count, total, mirrors := map[uint32]int{}, 0, 0
	for _, r := range p.order {
		if r.assume.seen && mirrored(r.Key.Address>>16) {
			if r.assume.fast {
				mirrors++
			} else {
				mirrors--
			}
		}
		for i, d := range r.reach.pages {
			if r.reach.live[i] {
				n := len(r.Blocks[i].Code)
				total += n
				if d.kind == baseConst {
					count[d.c] += n
				}
			}
		}
	}
	for value, n := range count {
		if n*10 >= total*9 {
			return base{baseConst, value}, mirrors > 0
		}
	}
	return base{kind: baseLow}, mirrors > 0
}

// targets lists the routines a block names.
func (p *Program) targets(b *Block, visit func(*routine)) {
	name := func(key ir.HandlerKey) {
		if t := p.at(key); t != nil {
			visit(t)
		}
	}
	if op, ok := b.call(); ok && !op.Indirect {
		if t := p.lookup(op); t != nil {
			visit(t)
		}
	}
	for _, key := range b.Dispatch {
		name(key)
	}
	for _, to := range b.Next {
		if to.Target < 0 {
			name(ir.HandlerKey{Address: to.PC, M: to.M, X: to.X})
		}
	}
}

func (t *tracer) push(r *routine) {
	if !t.queued[r] {
		t.queued[r] = true
		t.work = append(t.work, r)
	}
}

func (t *tracer) enter(r *routine, db, d base, fast bool) {
	if r.doomed() {
		return
	}
	if next := r.assume.join(db, d, fast); next != r.assume {
		r.assume = next
		t.push(r)
	}
}

func (t *tracer) drain() {
	for {
		for len(t.work) > 0 {
			r := t.work[0]
			t.work = t.work[1:]
			t.queued[r] = false
			t.visit(r)
		}
		for _, r := range t.order {
			if !t.unnamed[r] {
				continue
			}
			mx := r.Key.M<<1 | r.Key.X
			for _, key := range [2]pointerSet{{mx: mx, far: true}, {mx: mx, bank: t.canonical(byte(r.Key.Address >> 16))}} {
				if set := t.pointers[key]; set != nil && set.assume.seen {
					r.reach.pointed = true
					t.enter(r, set.assume.db, set.assume.d, set.assume.fast)
					t.finish(set, r.reach.exits)
				}
			}
		}
		if len(t.work) == 0 {
			return
		}
	}
}

// usually narrows the widths a call can return with, as a set like the one
// behind returns. Where a routine seems to keep the caller's on some paths
// only, the others are nearly always data read as code. They count only if what
// follows the call does not care, since a program can afford them there. Many
// routines behind one unknown pointer prove even less.
func (t *tracer) usually(r *routine, i int, back, mx uint8) uint8 {
	if back&(1<<mx) == 0 || back == 1<<mx {
		return back
	}
	if op, _ := r.Blocks[i].call(); op.Indirect {
		return 1 << mx
	}
	next := r.Blocks[i].Next
	n := slices.IndexFunc(next, func(to Edge) bool { return to.M<<1|to.X == mx })
	if n < 0 || next[n].Target < 0 {
		return 1 << mx
	}
	for other := uint8(0); other < 4; other++ {
		if back&(1<<other) != 0 && !t.ignores(r, next[n].Target, other^mx, 12) {
			back &^= 1 << other
		}
	}
	return back
}

// ignores says the code from a block on sets the given widths before anything
// depends on them. It gives up after some blocks.
func (t *tracer) ignores(r *routine, i int, widths uint8, limit int) bool {
	return t.ignoresBehind(r, i, widths, limit, nil)
}

// ignoreStep is one question ignores asks. Its answer depends on nothing else.
type ignoreStep struct {
	r      *routine
	block  int
	widths uint8
	limit  int
}

// ignoresBehind carries the questions that are still open. A call looks at
// the first block of its target with a budget of its own, so routines whose
// first blocks call each other would ask the same question for ever. Meeting
// an open one again means no path through it sets the widths: unknown.
func (t *tracer) ignoresBehind(r *routine, i int, widths uint8, limit int, open []ignoreStep) bool {
	if widths == 0 {
		return true
	}
	step := ignoreStep{r, i, widths, limit}
	if slices.Contains(open, step) {
		return false
	}
	open = append(open, step)
	b := &r.Blocks[i]
	if limit == 0 || b.Barrier != "" || b.Table != nil {
		return false
	}
	for j := range b.Code {
		if b.Code[j].Needs&widths != 0 {
			return false
		}
		if widths &^= b.Code[j].Sets; widths == 0 {
			return true
		}
	}
	if ret, ok := b.ret(); ok {
		return !ret.Interrupt // then the caller decides
	}
	if op, ok := b.call(); ok {
		to := t.lookup(op)
		return to != nil && len(to.Blocks) > 0 && t.ignoresBehind(to, to.Entry, widths, 1, open)
	}
	for _, to := range b.Next {
		if to.Target < 0 || !t.ignoresBehind(r, to.Target, widths, limit-1, open) {
			return false
		}
	}
	return len(b.Next) > 0
}

// visit follows D, DB and the stack depth through one routine.
func (t *tracer) visit(r *routine) {
	n := len(r.Blocks)
	if n == 0 && r.Key == (ir.HandlerKey{}) {
		return // one of t.pointers
	}
	if n == 0 {
		t.finish(r, anyExit)
		return
	}
	in := make([]facts, n)
	start := facts{seen: true, db: r.assume.db, d: r.assume.d, carry: -1, traced: true}
	start.widen(r.Blocks[r.Entry].M, r.Blocks[r.Entry].X)
	in[r.Entry] = start
	var out exits
	behind := func(to *routine) exits {
		if !slices.Contains(to.reach.waiting, r) {
			to.reach.waiting = append(to.reach.waiting, r)
		}
		return to.reach.exits
	}
	// A pointer most likely leads to the kind of bank the program runs in.
	far := func(to *routine, f *facts, fast bool) exits {
		t.enter(to, f.db, f.d, fast)
		return behind(to)
	}
	follow := func(to *routine, f *facts) exits { return far(to, f, r.assume.fast) }
	// leaves gives the returns behind a jump. The code it leads to can return
	// to an address this routine pushed, which shows when that is a constant
	// with code at it, and that code to another one below. Anything else on the
	// stack is there to be pulled.
	var leaves func(bank uint32, ends exits, f facts) exits
	returned := func(to *routine, address uint32, long bool, f facts) exits {
		to.reach.pointed = true
		ends := far(to, &f, r.enters(address, long)&0x80 != 0)
		f.pull(2)
		if long {
			f.pull(1)
		}
		return leaves(address>>16, ends, f)
	}
	leaves = func(bank uint32, ends exits, f facts) (out exits) {
		if f.depth <= 0 && !f.free {
			return ends
		}
		for mx := uint8(0); mx < 4; mx++ {
			for _, long := range [2]bool{false, true} {
				way := returnsAt(mx, long)
				if ends&way == 0 {
					continue
				}
				if address, ok := f.returnTo(bank, long); ok {
					if to := t.at(ir.HandlerKey{Address: address, M: mx >> 1, X: mx & 1}); to != nil {
						out |= returned(to, address, long, f)
						continue
					}
				}
				out |= way
			}
		}
		return out
	}
	work := []int{r.Entry}
	for len(work) > 0 {
		i := work[len(work)-1]
		work = work[:len(work)-1]
		b := &r.Blocks[i]
		f := in[i]
		m, x := r.run(i, &f, nil)
		if f.restored {
			f.d, f.restored = r.assume.d, false
		}
		if b.Banked {
			f.depth--
		}
		mx := m<<1 | x
		returns := anyExit // of a call in this block
		known := false     // whether a real callee returns that way
		// A target without a unit is most likely data that was read as code.
		// Assume that it keeps the widths, so it cannot make others suspect.
		unknown := returnsAt(mx, false) | returnsAt(mx, true)
		op, isCall := b.call()
		if isCall {
			switch {
			case b.Table != nil:
				returns = 0
				for _, address := range b.Table.Entries {
					if address == 0 {
						continue
					}
					if to := t.at(ir.HandlerKey{Address: address, M: b.M, X: b.X}); to != nil {
						returns |= follow(to, &f)
						known = true
					} else {
						returns |= unknown
					}
				}
			case op.Indirect:
				returns = 0
				if len(b.Dispatch) == 0 {
					returns = follow(t.computed(r, i, mx), &f)
					known = true
				}
			default:
				if to := t.lookup(op); to != nil {
					returns = far(to, &f, r.enters(*op.Target, op.Long)&0x80 != 0)
					known = true
				}
			}
		}
		for _, key := range b.Dispatch {
			ends := unknown
			if to := t.at(key); to != nil {
				to.reach.pointed = true
				ends = follow(to, &f)
				known = true
			}
			if isCall {
				returns |= ends
			} else {
				out |= leaves(key.Address>>16, ends, f)
			}
		}
		if (b.Indirect != 0 || b.Barrier == "dispatch" && !isCall) && len(b.Dispatch) == 0 {
			out |= leaves(b.PC>>16, follow(t.computed(r, i, mx), &f), f)
		}
		if ret, ok := b.ret(); ok && !ret.Interrupt {
			if address, known := f.returnTo(b.PC>>16, ret.Long); f.depth <= 0 && !f.free {
				out |= returnsAt(mx, ret.Long)
			} else if to := t.at(ir.HandlerKey{Address: address, M: m, X: x}); known && to != nil {
				out |= returned(to, address, ret.Long, f)
			} else {
				// It returns to an address it pushed. Below zero it pulled
				// what its dispatcher pushed, and still returns to a caller.
				out |= returnsAt(mx, ret.Long) | follow(t.computed(r, i, mx), &f)
			}
		}
		back := returns.behind(isCall && op.Long)
		if isCall {
			back = t.usually(r, i, back, mx)
		}
		if isCall && known {
			r.follow(i, back)
			b = &r.Blocks[i]
			for len(in) < len(r.Blocks) {
				in = append(in, facts{})
			}
		}
		listed := false
		for _, to := range b.Next {
			listed = listed || back&(1<<(to.M<<1|to.X)) != 0
		}
		for _, to := range b.Next {
			// The decoder allows for widths this callee never returns with.
			if isCall && back&(1<<(to.M<<1|to.X)) == 0 && (listed || back == 0) {
				continue
			}
			if to.Target >= 0 && r.reach.doomed[to.Target] {
				continue
			}
			if to.Target < 0 {
				if next := t.at(ir.HandlerKey{Address: to.PC, M: to.M, X: to.X}); next != nil {
					out |= leaves(to.PC>>16, far(next, &f, r.enters(to.PC, to.Long)&0x80 != 0), f)
				} else {
					out |= unknown
				}
				continue
			}
			old := in[to.Target]
			// Only the bases and pushed addresses matter here, so nothing
			// else has to converge.
			next := facts{seen: true, depth: f.depth, free: f.free, home: f.home, db: f.db, d: f.d, pushed: slices.Clone(f.pushed), carry: -1, traced: true}
			next.widen(to.M, to.X)
			if old.seen {
				next.joinBases(&old)
				next.depth, next.free, next.home = old.depth, old.free, old.home
			}
			if !old.seen || next.db != old.db || next.d != old.d || len(next.pushed) != len(old.pushed) {
				in[to.Target] = next
				work = append(work, to.Target)
			}
		}
	}
	r.reach.live, r.reach.pages = make([]bool, len(in)), make([]base, len(in))
	for i := range in {
		r.reach.live[i], r.reach.pages[i] = in[i].seen, in[i].d
	}
	if r.Opaque == "replaced" {
		// A hook stands in for this code. It calls what the code calls, as far
		// as anyone can tell, but nothing says how it returns.
		out = anyExit
	}
	t.finish(r, out)
}

func (t *tracer) finish(r *routine, out exits) {
	if out|r.reach.exits == r.reach.exits {
		return
	}
	r.reach.exits |= out
	for _, caller := range r.reach.waiting {
		t.push(caller)
	}
}

func (r *routine) doomed() bool { return len(r.Blocks) > 0 && r.reach.doomed[r.Entry] }

// findDoomed solves for the doomed blocks of the whole program. A call to a
// doomed routine dooms its block, and a block is doomed when everything that
// can follow it is. Loops are not.
func (p *Program) findDoomed() {
	p.solveDoomed()
	hopeless := func(r *routine) bool { return r.Vector && r.doomed() }
	if !slices.ContainsFunc(p.order, hopeless) {
		return
	}
	// No program ends where it starts, so something on its way was misread.
	// Do without the proofs that lead through calls.
	p.callsReturn = true
	p.solveDoomed()
	for _, r := range p.order {
		if hopeless(r) {
			clear(r.reach.doomed)
		}
	}
}

func (p *Program) solveDoomed() {
	callers := map[*routine][]*routine{}
	for _, r := range p.order {
		r.reach.doomed = make([]bool, len(r.Blocks))
		for i := range r.Blocks {
			b := &r.Blocks[i]
			r.reach.doomed[i] = b.breaks()
			p.targets(b, func(to *routine) { callers[to] = append(callers[to], r) })
		}
	}
	work := slices.Clone(p.order)
	for len(work) > 0 {
		r := work[0]
		work = work[1:]
		if len(r.Blocks) == 0 {
			continue
		}
		before := r.doomed()
		for changed := true; changed; {
			changed = false
			for i := len(r.Blocks) - 1; i >= 0; i-- {
				if !r.reach.doomed[i] && p.doomedBehind(r, i) {
					r.reach.doomed[i], changed = true, true
				}
			}
		}
		if r.doomed() && !before {
			work = append(work, callers[r]...)
		}
	}
}

func (p *Program) doomedBehind(r *routine, i int) bool {
	b := &r.Blocks[i]
	if op, ok := b.call(); ok && !op.Indirect && b.Table == nil && !p.callsReturn {
		if t := p.lookup(op); t != nil && t.doomed() {
			return true
		}
	}
	if len(b.Next) == 0 || b.Indirect != 0 || len(b.Dispatch) > 0 {
		return false // it returns, or goes where the list may not say
	}
	for _, to := range b.Next {
		if to.Target >= 0 {
			if !r.reach.doomed[to.Target] {
				return false
			}
		} else if t := p.at(ir.HandlerKey{Address: to.PC, M: to.M, X: to.X}); t == nil || !t.doomed() {
			return false
		}
	}
	return true
}

// breaks reports an instruction that ends the program.
func (b *Block) breaks() bool {
	switch b.Barrier {
	case "invalid_target", "break":
		return true
	case "cop_dispatch":
		return false // the game gives COP a meaning
	}
	for i := range b.Code {
		for _, raw := range b.Code[i].Ops {
			if op, ok := raw.(ir.Stop); ok && !op.Wait {
				return true
			}
		}
	}
	return false
}

// findBanked marks the calls that pull the bank a PHK pushed for them.
func (p *Program) findBanked() {
	for changed := true; changed; {
		changed = false
		for _, r := range p.order {
			kinds := r.reach.returns
			for i := range r.Blocks {
				b := &r.Blocks[i]
				if r.reach.doomed[i] {
					continue
				}
				if ret, ok := b.ret(); ok && !ret.Interrupt {
					if ret.Long {
						kinds |= returnsFar
					} else {
						kinds |= returnsShort
					}
				}
				if _, ok := b.call(); ok {
					continue
				}
				if b.Indirect != 0 || b.Barrier != "" || len(b.Dispatch) > 0 {
					kinds |= returnsAnyhow
				}
				for _, to := range b.Next {
					if to.Target >= 0 {
						continue
					}
					if t := p.at(ir.HandlerKey{Address: to.PC, M: to.M, X: to.X}); t != nil {
						kinds |= t.reach.returns
					} else {
						kinds |= returnsAnyhow
					}
				}
			}
			if kinds != r.reach.returns {
				r.reach.returns, changed = kinds, true
			}
		}
	}
	for _, r := range p.order {
		for i := range r.Blocks {
			b := &r.Blocks[i]
			op, ok := b.call()
			if !ok || op.Long || op.Indirect || b.Table != nil {
				continue
			}
			if t := p.lookup(op); t == nil || t.reach.returns != returnsFar {
				continue
			}
			f := facts{seen: true, carry: -1}
			f.widen(b.M, b.X)
			r.run(i, &f, func(_ *Instr, raw ir.Op, at *facts, _, _ uint8) {
				if _, ok := raw.(ir.Call); ok {
					n := len(at.pushed)
					b.Banked = n > 0 && at.pushed[n-1].Known() && at.pushed[n-1].Min == b.PC>>16&0xff
				}
			})
		}
	}
}
