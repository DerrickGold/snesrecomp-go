package promote

import (
	"fmt"
	"slices"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// callKind says how a promoted body performs one direct call.
type callKind uint8

const (
	callNone callKind = iota
	// callDirect enters another promoted body as a plain C function. The
	// guest return address is still stored on the guest stack.
	callDirect
	// callOrdinary commits everything and uses the ordinary call runtime,
	// which honors hooks, live widths and nonlocal returns.
	callOrdinary
	// callIndexed is the same for JSR (abs,X). The runtime enters a promoted
	// target directly, in a light activation.
	callIndexed
	// callOpen does that for a known target. It is the form for a promoted
	// routine that needs an activation, or returns in an unusual way.
	callOpen
	// callTable calls through a resolved table. Entries with a closed target
	// are entered directly. A repeated open target may use a light
	// activation. Other entries keep the ordinary dispatch helper.
	callTable
)

// leave says how a block without a local successor ends the routine.
type leave uint8

const (
	leaveNone leave = iota
	// leaveReturn finds S where the routine was entered.
	leaveReturn
	// leaveFrame returns with bytes pushed or pulled in between, so the
	// runtime has to find out whose frame it is.
	leaveFrame
	// leaveIndirect jumps through a pointer.
	leaveIndirect
	// leaveTable jumps through a resolved table.
	leaveTable
	// leaveInterrupt is an RTI.
	leaveInterrupt
)

// direct reports a table whose every entry is closed. Empty entries hand the
// block back, so they do not count.
func (c *call) direct(t *Table) bool {
	for n, target := range c.targets {
		if target == nil && t.Entries[n] != 0 {
			return false
		}
	}
	return true
}

// tail is a jump into another unit. A direct one runs its promoted body in
// place of the rest of this one.
type tail struct {
	target *routine
	long   bool // a JML. Only the caller of an RTL routine restores PB.
	direct bool
	// light jumps to a promoted routine that needs this activation, which the
	// runtime then hands over to it.
	light bool
	piece bool // a shared part of this same routine
}

// routine is one unit's plan. A closed routine can only finish, or stop at a
// failed check. Callers may enter it without an activation, because the
// runtime can rebuild the activations if it does stop. An open routine makes
// ordinary calls or hands blocks back by design, so it always owns one.
type routine struct {
	*Unit
	predicted                                     map[int]*routine
	leavesEnabled, recordsEnabled, returnsEnabled bool
	dispatchHandler                               bool
	beam, loopRecords                             bool
	assume                                        assumption
	reach                                         reach
	start                                         facts // what the body expects on entry
	// piece numbers a function that only other promoted bodies enter. It has
	// no activation, no entry check and no ordinary body of its own.
	piece     int
	surveying bool
	why       string // the first reason to be open
	text      function
	labels    map[uint32]Resume // the ordinary block behind each resume code
	in        []facts
	live      []state           // live into each block
	dirty     []state           // may differ from CpuState on entry to each block
	widths    []int8            // M<<1|X held by CpuState, -1 when paths disagree
	checks    []check           // proved at the start of a block, or the block is handed back
	copies    map[widthCopy]int // see widths.go
	guards    []guards
	host      []hostReach // what the first instruction of each block can reach
	furthest  [2]uint32   // see measure
	objects   []state     // index registers that point to objects, see findObjects
	fields    state       // index registers with a small offset behind them somewhere
	namesLow  bool        // some operand is a place in low work RAM through DB
	stop      []string
	calls     []call
	leaves    []leave
	tails     [][]tail // aligned with Next

	writes             state // cached fields this or a direct callee may change
	entry              state // fields CpuState must hold on entry
	writesDB, writesD  bool
	needDB, needD      bool
	needPB             bool
	low, above, height int // guest stack bytes below and above S, call depth
	exits              map[[2]uint8]bool
	short, long        bool
	returns            uint32 // PC of one RTS or RTL
	popped             bool   // it pulls bytes its caller pushed
	movesPB            bool   // it can end in another bank, behind a JML
	open               bool
	reason             string // not promoted at all
	done               bool
}

type check uint8

const (
	checkDB check = 1 << iota
	checkD
)

type call struct {
	kind   callKind
	target *routine // for a mixed table, the repeated open target
	op     *ir.Call
	// For callTable, the closed target of each entry or nil.
	targets []*routine
}

// Program plans every unit of one ROM.
type Program struct {
	routines map[ir.HandlerKey]*routine
	order    []*routine
	// canonical maps a bank to the one that owns its code.
	canonical func(byte) byte
	// instructions counts the decoded program, with all its copies.
	instructions int
	// orphans counts routines only unreachable code names.
	orphans int
	// careful makes the trace follow computed transfers at every width.
	careful bool
	// callsReturn says that a call to a doomed routine proves nothing.
	callsReturn bool
	ways        map[ir.HandlerKey]Way
	// Checking marks in every body which blocks it finishes and why it hands
	// others back, for the promoted-body check.
	Checking bool
	// Usage is about all routines, also those that a choice left out.
	Usage Usage
}

// maxHeight bounds the chain of activations a stopped body can rebuild.
const maxHeight = 24

// unreached marks blocks the trace never got to. Unlike the other reasons to
// stop, this one is not expected to happen.
const unreached = "unreached"

// maxVisits bounds a range that keeps growing around a loop.
const maxVisits = 72

// Plan proves what it can about each unit. It never consults a profile, a
// game name or an address list. Where an access may reach a register of the
// host, the block has to begin there. Only the facts tell, so the units are
// cut and planned again until no such place is left.
func Plan(units []*Unit, canonical func(byte) byte) *Program {
	return PlanChoice(units, canonical, Choice{})
}

// settle plans until nobody asks for another cut. The routines in out keep
// their ordinary bodies, for the reason given.
func settle(units []*Unit, canonical func(byte) byte, out map[ir.HandlerKey]string) *Program {
	ways, splits := ways(units, canonical), Splits{}
	for {
		p := planned(units, canonical, splits, out)
		more := false
		for _, r := range p.order {
			if r.reason == "" {
				more = r.request(splits) || more
			}
		}
		if !more {
			p.ways = ways
			return p
		}
	}
}

func planned(units []*Unit, canonical func(byte) byte, splits Splits, out map[ir.HandlerKey]string) *Program {
	cut := make([]*Unit, len(units))
	for i, u := range units {
		if u != nil {
			cut[i] = u.cut(splits)
			if out[u.Key] != "" {
				own := *cut[i]
				cut[i] = &own
			}
		}
	}
	p := program(cut, canonical)
	p.trace() // through everything, whether it gets a fast body or not
	for _, r := range p.order {
		if why := out[r.Key]; why != "" && r.Opaque == "" {
			r.Opaque = why
		}
	}
	for _, r := range p.order {
		for i := range r.Blocks {
			p.instructions += len(r.Blocks[i].Code)
		}
		if r.Opaque == "" && len(r.Blocks) > 0 {
			r.survey()
		}
	}
	p.share()
	for _, r := range p.order {
		p.plan(r, map[*routine]bool{})
	}
	return p
}

func program(units []*Unit, canonical func(byte) byte) *Program {
	p := &Program{routines: make(map[ir.HandlerKey]*routine, len(units)), canonical: canonical}
	for _, u := range units {
		if u != nil {
			r := &routine{Unit: u}
			p.routines[u.Key] = r
			p.order = append(p.order, r)
		}
	}
	return p
}

// Way says whether the program gets to a variant of a routine.
type Way uint8

const (
	NoWay   Way = iota // nothing enters it
	Entered            // something can
	DeadEnd            // nothing would: it can only end in a BRK or STP
)

// ways looks for a way into every variant with a trace that takes every width
// a transfer seems to run with. The one for promoted bodies leaves out what is
// more likely a misread entry, because it would only be in the way there. Code
// that goes missing is another matter.
func ways(units []*Unit, canonical func(byte) byte) map[ir.HandlerKey]Way {
	copies := make([]*Unit, len(units))
	for i, u := range units {
		if u != nil {
			own := *u // the trace adds blocks
			own.Blocks = slices.Clone(u.Blocks)
			copies[i] = &own
		}
	}
	p := program(copies, canonical)
	p.careful = true
	p.trace()
	out := make(map[ir.HandlerKey]Way, len(p.order))
	for _, r := range p.order {
		switch {
		case r.doomed():
			out[r.Key] = DeadEnd
		case r.assume.seen:
			out[r.Key] = Entered
		default:
			out[r.Key] = NoWay
		}
	}
	return out
}

// survey runs the value analysis over a whole unit, with every call opaque.
// It finds the blocks a promoted body can reach and what holds there.
func (r *routine) survey() {
	n := len(r.Blocks)
	r.stop, r.calls, r.leaves, r.tails = make([]string, n), make([]call, n), make([]leave, n), make([][]tail, n)
	for i := range r.Blocks {
		b := &r.Blocks[i]
		r.stop[i] = b.Barrier
		if r.stop[i] == "" {
			r.stop[i] = b.unsupported()
		}
		if r.stop[i] == "" && !r.reach.live[i] {
			r.stop[i] = unreached
		}
		if op, ok := b.call(); ok && r.stop[i] == "" {
			r.calls[i] = call{kind: callOrdinary, op: op}
		}
	}
	r.start = entryFacts(r.assume, r.Blocks[r.Entry].M, r.Blocks[r.Entry].X)
	r.surveying = true
	r.flow()
	r.surveying = false
}

func (b *Block) call() (*ir.Call, bool) {
	if len(b.Code) == 0 {
		return nil, false
	}
	for _, raw := range b.last().Ops {
		if c, ok := raw.(ir.Call); ok {
			return &c, true
		}
	}
	return nil, false
}

func (b *Block) ret() (*ir.Return, bool) {
	if len(b.Code) == 0 {
		return nil, false
	}
	for _, raw := range b.last().Ops {
		if c, ok := raw.(ir.Return); ok {
			return &c, true
		}
	}
	return nil, false
}

func (p *Program) lookup(c *ir.Call) *routine {
	if c.Target == nil {
		return nil
	}
	return p.at(ir.HandlerKey{Address: *c.Target & 0xffffff, M: c.EntryM & 1, X: c.EntryX & 1})
}

// at finds a unit by address, through the bank that owns a mirror.
func (p *Program) at(key ir.HandlerKey) *routine {
	if r := p.routines[key]; r != nil {
		return r
	}
	key.Address = uint32(p.canonical(byte(key.Address>>16)))<<16 | key.Address&0xffff
	return p.routines[key]
}

func (p *Program) plan(r *routine, active map[*routine]bool) {
	if r.done {
		return
	}
	active[r] = true
	defer func() {
		delete(active, r)
		r.done = true
	}()
	n := len(r.Blocks)
	if r.Opaque != "" || n == 0 {
		r.reason = r.Opaque
		return
	}
	r.stop = make([]string, n)
	r.calls = make([]call, n)
	r.leaves = make([]leave, n)
	r.tails = make([][]tail, n)
	for i := range r.Blocks {
		b := &r.Blocks[i]
		r.stop[i] = b.Barrier
		if r.stop[i] == "" {
			r.stop[i] = b.unsupported()
		}
		if r.stop[i] != "" {
			continue
		}
		r.tails[i] = make([]tail, len(b.Next))
		for e, to := range b.Next {
			if to.Target >= 0 {
				continue
			}
			t := to.Piece
			if t == nil {
				t = p.at(ir.HandlerKey{Address: to.PC & 0xffffff, M: to.M, X: to.X})
			}
			if t == nil {
				r.stop[i] = "external_edge"
				break
			}
			if !active[t] {
				p.plan(t, active)
			}
			r.tails[i][e] = tail{target: t, long: to.Long}
			if to.Piece != nil {
				r.tails[i][e].piece = true
				r.tails[i][e].direct = t.done && t.reason == ""
			} else {
				pb := r.enters(to.PC, to.Long)
				r.tails[i][e].direct = t.done && t.closed() && t.carries(pb)
				r.tails[i][e].light = t.done && t.enterable(pb)
			}
		}
		if b.Indirect != 0 {
			r.leaves[i] = leaveIndirect
			continue
		}
		if b.Table != nil && b.Table.Tail {
			r.leaves[i] = leaveTable
			continue
		}
		op, ok := b.call()
		if !ok || r.stop[i] != "" {
			continue
		}
		for _, to := range b.Next {
			if to.Target < 0 && to.Piece == nil || to.Twin != b.Next[0].Twin || to.Twin > maxTwin {
				r.stop[i] = "call_continuation"
			}
		}
		// A width with no body of its own keeps the runtime's routing.
		c := call{kind: callOrdinary, op: op}
		if b.Table != nil {
			c.kind = callTable
			c.targets = make([]*routine, len(b.Table.Entries))
			for n, address := range b.Table.Entries {
				t := p.at(ir.HandlerKey{Address: address, M: b.M, X: b.X})
				if address == 0 || t == nil {
					continue
				}
				if !active[t] {
					p.plan(t, active)
				}
				near := ir.Call{Target: &address, SourcePC: op.SourcePC}
				if t.done && t.accepts(b, &near, r.bank()) && byte(address>>16) == byte(b.PC>>16) {
					c.targets[n] = t
				}
			}
			c.target = p.tableOpen(r, b, &c)
		} else if op.Indirect {
			c.kind = callIndexed
		} else if t := p.lookup(op); t != nil {
			if !active[t] {
				p.plan(t, active)
			}
			switch {
			case t.done && t.accepts(b, op, r.enters(*op.Target, op.Long)):
				c.kind, c.target = callDirect, t
			case t.done && t.enterable(r.enters(*op.Target, op.Long)):
				c.kind, c.target = callOpen, t
			}
		}
		r.calls[i] = c
	}
	if r.stop[r.Entry] != "" {
		r.reason = r.stop[r.Entry]
		return
	}
	r.flow()
	if r.stop[r.Entry] != "" {
		r.reason = r.stop[r.Entry] // found by following the facts
		return
	}
	r.summarize()
	r.solveDirty()
	r.solveLive()
}

// tableOpen recognizes a repeated destination in a mixed near-call table.
// The majority threshold is a size heuristic: replacing the sparse direct
// records with byte selectors pays for the extra call and its descriptor.
// It is never a prediction about which index the guest will use.
func (p *Program) tableOpen(r *routine, b *Block, c *call) *routine {
	entries := b.Table.Entries
	if len(entries) < 16 || len(entries) > 255 || b.Banked || b.Table.Long || c.op.Long ||
		!slices.ContainsFunc(c.targets, func(t *routine) bool { return t != nil }) {
		return nil
	}
	counts := make(map[uint32]int)
	for _, address := range entries {
		counts[address]++
		if counts[address] <= len(entries)/2 || address == 0 || address>>16 != b.PC>>16 {
			continue
		}
		t := p.at(ir.HandlerKey{Address: address, M: b.M, X: b.X})
		if t != nil && t.Key.Address == address && t.done && t.open && t.enterable(r.bank()) {
			return t
		}
		return nil
	}
	return nil
}

// maxStack bounds what a routine asks of the stack on behalf of the routines
// it enters, so that one long chain does not make a check fail early.
const maxStack = 768

// enterable reports a body the runtime may enter without its entry check when
// the caller's facts already prove it.
func (r *routine) enterable(pb uint32) bool {
	return r.reason == "" && !r.Hooked && r.carries(pb) && r.low < maxStack
}

// closed reports a body that other bodies may enter without an activation.
func (r *routine) closed() bool {
	return r.reason == "" && !r.open && !r.Hooked && r.height < maxHeight && len(r.exits) > 0
}

// holds checks the bases this body was compiled for against a caller's facts.
func (r *routine) holds(f *facts) bool {
	return (!r.needDB || f.db.implies(r.start.db, lowBank)) && (!r.needD || f.d.implies(r.start.d, lowPage))
}

// carries checks that a transfer leaves PB holding the bank this body was
// compiled for, rather than a mirror of it.
func (r *routine) carries(pb uint32) bool { return !r.needPB || r.bank() == pb }

// accepts checks everything about a direct call that is independent of the
// caller's facts. Bank and page requirements are checked by flow.
func (r *routine) accepts(b *Block, op *ir.Call, pb uint32) bool {
	if !r.closed() || (op.Long || b.Banked) == r.short || !r.carries(pb) {
		return false
	}
	for exit := range r.exits {
		if !slices.ContainsFunc(b.Next, func(to Edge) bool { return [2]uint8{to.M, to.X} == exit }) {
			return false
		}
	}
	return true
}

// leavesUnit says that the ordinary body has no block to continue at behind
// this one, because another routine begins there.
func (b *Block) leavesUnit() bool {
	return slices.ContainsFunc(b.Next, func(to Edge) bool { return to.Target < 0 && to.Piece == nil })
}

func (b *Block) unsupported() string {
	// A width or decimal mismatch after PLP must resume at a label in
	// this ordinary body. Stop before pulling if the successor is external.
	if b.pullsP() && (len(b.Next) != 1 || b.leavesUnit()) {
		return "status_resume"
	}
	if b.Yields && b.leavesUnit() {
		return "yield_edge"
	}
	for i := range b.Code {
		ins := &b.Code[i]
		for _, raw := range ins.Ops {
			if _, _, ok := effects(raw, ins.M, ins.X); !ok {
				return "unsupported:" + describe(raw)
			}
		}
	}
	return ""
}

func describe(raw ir.Op) string {
	name := strings.TrimPrefix(fmt.Sprintf("%T", raw), "ir.")
	switch op := raw.(type) {
	case ir.SetFlag:
		name += fmt.Sprintf(" %s=%d", op.Flag, op.Value)
	case ir.SepFlags:
		name += " decimal"
	case ir.Transfer:
		name += fmt.Sprintf(" to %s", op.Destination)
	case ir.Stop:
		name += fmt.Sprintf(" wait=%t", op.Wait)
	}
	return name
}

// flow computes facts to a fixed point over the blocks a promoted body owns.
func (r *routine) flow() {
	n := len(r.Blocks)
	r.in = make([]facts, n)
	r.checks, r.guards, r.host = make([]check, n), make([]guards, n), make([]hostReach, n)
	r.findObjects()
	r.measure()
	visits := make([]int, n)
	r.in[r.Entry] = r.start
	work := []int{r.Entry}
	queued := make([]bool, n)
	for len(work) > 0 {
		i := work[0]
		work = work[1:]
		queued[i] = false
		if r.stop[i] != "" {
			continue
		}
		r.walk(i, nil, func(edge int, f facts) {
			to := r.Blocks[i].Next[edge]
			t := to.Target
			if t < 0 {
				if to.Piece != nil && !f.under(to.Piece.start, to.M) {
					r.tails[i][edge].direct = false
				}
				return
			}
			old := r.in[t]
			if old.seen && !old.sameMode(&f) {
				return // emitted as an exit along this one edge
			}
			next := old.join(f)
			visits[t]++
			if visits[t] > maxVisits && !next.equal(old) {
				next.widen(r.Blocks[t].M, r.Blocks[t].X)
			}
			if !next.equal(old) {
				r.in[t] = next
				if !queued[t] {
					queued[t] = true
					work = append(work, t)
				}
			}
		})
	}
}

// demand finds what a block needs from its bases before any of it runs. The
// bases cannot change inside a block, because the units are split after every
// instruction that writes one.
func (r *routine) demand(i int, in facts) (c check) {
	f := in
	if f.db.kind == baseAny {
		f.db.kind = baseLow
	}
	if f.d.kind == baseAny {
		f.d.kind = baseLow
	}
	r.run(i, &f, func(_ *Instr, raw ir.Op, at *facts, _, _ uint8) {
		switch op := raw.(type) {
		case ir.PushReg:
			// Pushing a known base makes the pushed byte known.
			if op.Reg == ir.DB && at.db.kind == baseConst {
				c |= checkDB
			}
			if op.Reg == ir.D && at.d.kind == baseConst {
				c |= checkD
			}
		case ir.Transfer:
			if op.Source == ir.D && at.d.kind == baseConst {
				c |= checkD
			}
		}
		seg, width, ok := operand(raw)
		if !ok {
			return
		}
		if inner, ok := pointer(seg); ok {
			if p, _ := at.classify(inner, 2); p.usesD {
				c |= checkD
			}
			if seg.Kind != ir.DPIndirectLong && at.db.kind == baseConst {
				c |= checkDB
			}
			return
		}
		p, _ := at.classify(seg, width)
		if p.usesD {
			c |= checkD
		}
		if p.usesDB {
			c |= checkDB
		}
	})
	for _, t := range append([]*routine{r.calls[i].target}, r.calls[i].targets...) {
		if t == nil {
			continue
		}
		if t.needDB {
			c |= checkDB
		}
		if t.needD {
			c |= checkD
		}
	}
	return c
}

func operand(raw ir.Op) (ir.SegRef, int, bool) {
	switch op := raw.(type) {
	case ir.Read:
		return op.Seg, op.Width, true
	case ir.Write:
		return op.Seg, op.Width, true
	case ir.IncMem:
		return op.Seg, op.Width, true
	case ir.BitSetMem:
		return op.Seg, op.Width, true
	case ir.BitClearMem:
		return op.Seg, op.Width, true
	case ir.PushEffectiveAddress:
		if op.Seg.Kind == ir.DPIndirect {
			return ir.SegRef{Kind: ir.Direct, Offset: op.Seg.Offset}, 2, true
		}
	}
	return ir.SegRef{}, 0, false
}

type visitor func(ins *Instr, op ir.Op, before *facts, m, x uint8)

// run applies a block's operations to f and returns the final widths.
func (r *routine) run(i int, f *facts, visit visitor) (uint8, uint8) {
	b := &r.Blocks[i]
	m, x := b.M, b.X
	pb := r.bank()
	for j := range b.Code {
		ins := &b.Code[j]
		v := newValues()
		for _, raw := range ins.Ops {
			if visit != nil {
				visit(ins, raw, f, m, x)
			}
			m, x = f.step(raw, v, m, x, pb)
		}
	}
	f.slid = 0
	if f.free {
		f.slid, f.depth = f.depth, 0
	}
	return m, x
}

// movesStack reports TCS or TXS, which ends its block.
func (b *Block) movesStack() bool {
	if len(b.Code) == 0 {
		return false
	}
	for _, raw := range b.last().Ops {
		if op, ok := raw.(ir.Transfer); ok && op.Destination == ir.S {
			return true
		}
	}
	return false
}

// needsFrame reports a block that cannot run while S points into a buffer, nor
// end in decimal mode.
func (b *Block) needsFrame() bool {
	_, isCall := b.call()
	_, isReturn := b.ret()
	return isCall || isReturn || b.Indirect != 0 || b.Table != nil || b.Yields || b.Poll != "" || b.pullsP() ||
		slices.ContainsFunc(b.Next, func(to Edge) bool { return to.Target < 0 && to.Piece == nil })
}

// start returns the facts after a block's own checks.
func (r *routine) checked(i int) facts {
	f := r.guarded(i)
	if c := r.checks[i]; c != 0 {
		if c&checkDB != 0 {
			f.db = base{kind: baseLow}
		}
		if c&checkD != 0 {
			f.d = r.expectedPage(f)
			f.restored = false
		}
	}
	return f
}

// expectedPage is what a block's test of an unknown D lets through.
func (r *routine) expectedPage(f facts) base {
	if f.restored && r.start.d.kind == baseConst {
		return r.start.d
	}
	return base{kind: baseLow}
}

// guarded returns the facts after the index tests alone.
func (r *routine) guarded(i int) facts {
	f := r.in[i]
	f.objects = r.objects[i]
	// What an entry check would have to establish is no evidence.
	known := f.db.kind != baseAny && (!f.entryDB || r.assume.db.kind != baseAny)
	if f.lowBank = r.fields; known || r.namesLow || r.checks[i]&checkDB != 0 {
		f.lowBank = sX | sY
	}
	f.x, f.y = r.guards[i][0].apply(f.x), r.guards[i][1].apply(f.y)
	return f
}

// walk visits a block and reports the facts along each edge.
func (r *routine) walk(i int, visit visitor, out func(edge int, f facts)) {
	b := &r.Blocks[i]
	in := r.in[i]
	r.checks[i], r.guards[i] = 0, guards{}
	// A bounded index makes more operands work RAM, which can ask for a base.
	// A checked base in turn makes more operands worth a bound.
	for {
		checks, guards := r.checks[i], r.guards[i]
		want := r.demand(i, r.guarded(i))
		if want&checkDB != 0 && in.db.kind == baseAny {
			r.checks[i] |= checkDB
		}
		if want&checkD != 0 && in.d.kind == baseAny {
			r.checks[i] |= checkD
		}
		r.guards[i] = r.guard(i, r.checked(i)).or(guards)
		if r.checks[i] == checks && r.guards[i] == guards {
			break
		}
	}
	f := r.checked(i)
	if c := &r.calls[i]; c.kind == callDirect || c.kind == callOpen {
		// A constant base can contradict the callee. Then the ordinary
		// route decides at run time.
		if !c.target.holds(&f) {
			c.kind, c.target = callOrdinary, nil
		}
	} else if c.kind == callTable {
		if c.target != nil && !c.target.holds(&f) {
			c.target = nil
		}
		for n, t := range c.targets {
			if t != nil && !t.holds(&f) {
				c.targets[n] = nil
			}
		}
	}
	r.host[i] = r.begins(i, f)
	if b.Poll != "" && r.host[i] != hostNever && !r.alone(i) {
		r.stop[i] = "poll_host"
		return
	}
	if r.host[i] == hostAlways && b.leavesUnit() {
		r.stop[i] = "yield_edge"
		return
	}
	needsFrame := b.needsFrame() || r.host[i] == hostAlways
	if in.free && needsFrame {
		r.stop[i] = "free_stack"
		return
	}
	lowest := f.depth
	m, x := r.run(i, &f, func(ins *Instr, op ir.Op, at *facts, m, x uint8) {
		if !in.free {
			lowest = min(lowest, at.depth)
		}
		if visit != nil {
			visit(ins, op, at, m, x)
		}
	})
	lowest = min(lowest, f.depth)
	if f.decimal && needsFrame {
		r.stop[i] = "decimal"
		return
	}
	if !r.surveying && r.oddPointer(i) {
		r.stop[i] = "io_pointer"
		return
	}
	if !r.surveying && r.farStack(i) {
		r.stop[i] = "far_stack"
		return
	}
	r.popped = r.popped || lowest < 0
	if ret, ok := b.ret(); ok {
		r.leaves[i] = leaveReturn
		if ret.Interrupt {
			r.leaves[i] = leaveInterrupt
		} else if f.depth != 0 {
			// It drops its caller's frame, or returns to an address it pushed.
			r.leaves[i] = leaveFrame
		}
		return
	}
	for e := range r.tails[i] {
		t := &r.tails[i][e]
		if t.target == nil || t.piece {
			continue
		}
		holds := t.target.holds(&f)
		t.direct = t.direct && holds && f.depth == 0
		t.light = t.light && holds
	}
	if c := r.calls[i]; c.kind != callNone {
		if b.Banked {
			f.depth--
		}
		f.pushed, f.carry = nil, -1
		f.forget()
		for e, to := range b.Next {
			g := f
			if t := c.target; c.kind == callDirect {
				r.forgetWrites(&g, t.writes, m, to)
			} else {
				g.widen(to.M, to.X)
			}
			out(e, g)
		}
		return
	}
	for e, to := range b.Next {
		g := f
		g.pushed = slices.Clone(f.pushed)
		if br, ok := b.branch(); ok {
			value := br.TakeIf
			if e == 0 {
				value = 1 - value
			}
			g.refine(br.Flag, value, m, x)
		}
		// PLP ends its block. Its widths are checked before this edge.
		g.setM(m, to.M)
		if to.X != 0 && x == 0 {
			g.narrowIndexes()
		}
		if r.waits(i, to) {
			// An interrupt handler restores what it uses, but nothing here
			// depends on that.
			g.pushed = nil
			g.widen(to.M, to.X)
			g.carry = -1
			g.forget()
		}
		out(e, g)
	}
}

func (b *Block) branch() (ir.CondBranch, bool) {
	if len(b.Code) == 0 {
		return ir.CondBranch{}, false
	}
	for _, raw := range b.last().Ops {
		if c, ok := raw.(ir.CondBranch); ok {
			return c, true
		}
	}
	return ir.CondBranch{}, false
}

func (r *routine) forgetWrites(f *facts, writes state, m uint8, to Edge) {
	if writes&(sA|sB) != 0 {
		f.a, f.lo, f.hi = below(2), below(1), below(1)
	} else {
		f.setM(m, to.M)
	}
	if writes&sX != 0 {
		f.x = below(2 - int(to.X))
	}
	if writes&sY != 0 {
		f.y = below(2 - int(to.X))
	}
	if to.X != 0 {
		f.narrowIndexes()
	}
}

// callerBytes is how far above its own frame a routine plausibly reads
// arguments. Every entry is checked for the room, so an unlikely path must not
// ask for more on behalf of the others.
const callerBytes = 32

func (r *routine) farStack(i int) (far bool) {
	f := r.checked(i)
	r.run(i, &f, func(_ *Instr, raw ir.Op, at *facts, _, _ uint8) {
		seg, width, ok := operand(raw)
		if !ok {
			return
		}
		if inner, ok := pointer(seg); ok {
			seg, width = inner, 2
		}
		far = far || seg.Kind == ir.Stack && !at.free && int(seg.Offset)-at.depth+width > callerBytes
	})
	return far
}

// oddPointer finds an indirect access whose pointer is itself in I/O space.
// The ordinary body may read such a pointer more than once.
func (r *routine) oddPointer(i int) (odd bool) {
	f := r.checked(i)
	r.run(i, &f, func(_ *Instr, raw ir.Op, at *facts, _, _ uint8) {
		if seg, _, ok := operand(raw); ok {
			if inner, ok := pointer(seg); ok {
				p, _ := at.classify(inner, 2)
				odd = odd || p.kind == placeBus
			}
		}
	})
	return odd
}

// Summary counts what the plan covers, by guest instruction. Shared code
// Ways says of every variant whether the program gets to it.
func (p *Program) Ways() map[ir.HandlerKey]Way { return p.ways }

// counts once.
func (p *Program) Summary() string {
	var pieces, promoted, closed, covered, direct, open, ordinary int
	for _, r := range p.order {
		if r.reason != "" {
			continue
		}
		if r.piece != 0 {
			pieces++
		} else {
			promoted++
			if !r.open {
				closed++
			}
		}
		for i := range r.Blocks {
			if !r.owned(i) {
				continue
			}
			covered += len(r.Blocks[i].Code)
			switch r.calls[i].kind {
			case callDirect:
				direct++
			case callOpen:
				open++
			case callOrdinary:
				ordinary++
			}
		}
	}
	return fmt.Sprintf("%d of %d routines, %d closed, and %d shared pieces, %d instructions for %d decoded, %d direct, %d open and %d ordinary calls",
		promoted, len(p.routines), closed, pieces, covered, p.instructions, direct, open, ordinary)
}

// Stops counts, per reason, the blocks and whole units left to the ordinary
// bodies.
func (p *Program) Stops() map[string]int {
	counts := map[string]int{}
	for _, r := range p.order {
		if r.reason != "" {
			counts["unit:"+r.reason]++
			continue
		}
		for i := range r.Blocks {
			if !r.in[i].seen {
				continue
			}
			if r.stop[i] != "" {
				counts[r.stop[i]]++
			}
			for _, t := range r.tails[i] {
				if t.piece && !t.direct {
					counts["piece_facts"]++
				}
			}
		}
	}
	return counts
}

// Entry is one routine's line in the census.
type Entry struct {
	PC   uint32
	M, X uint8
	// The C functions of a routine, for a platform that places them. Callers
	// use Function. With a Fast body, Ordinary is a fallback that can go
	// wherever rarely used code does. Without one it is Function itself.
	Function, Fast, Ordinary string `json:",omitempty"`
	LeftOut                  bool   `json:",omitempty"` // by -fdrop-unreached
	Reason                   string `json:",omitempty"`
	Open                     bool
	Why                      string `json:",omitempty"`
	Instructions, Covered    int
	Callers                  int // direct call sites in the whole program
	// Weight estimates how often an instruction of the routine runs, from its
	// loops and those around its callers. Only comparisons mean something.
	Weight                  float64
	Direct, Runtime, Height int // calls to fast bodies and through the runtime, and the depth of the first
	Piece                   int
	Bank                    uint32 // PB while it runs
	PCs                     []uint32
	Stops                   map[string]int `json:",omitempty"`
	Blocks                  []EntryBlock
}

// EntryBlock is one block of a body. A key has the PC, and the widths of the
// ordinary block as M<<1|X from bit 24, like the coverage of the check. Next
// has the blocks that can follow, in whatever body they are, without calls.
type EntryBlock struct {
	Key          uint32
	Next         []uint32 `json:",omitempty"`
	Instructions int
	Stop         string `json:",omitempty"` // why it stays ordinary
	Host         string `json:",omitempty"` // whether its first access runs a callback
}

// Census lists every routine with its coverage and its static callers.
func (p *Program) Census() []Entry {
	callers := map[*routine]int{}
	for _, r := range p.order {
		for i := range r.Blocks {
			if op, ok := r.Blocks[i].call(); ok && op.Target != nil {
				if t := p.lookup(op); t != nil {
					callers[t]++
				}
			}
		}
	}
	var out []Entry
	for i, r := range p.order {
		e := Entry{Weight: p.Usage.Routines[i].Weight, PC: r.Key.Address, M: r.Key.M, X: r.Key.X, Reason: r.reason, Open: r.open, Why: r.why, Callers: callers[r], Height: r.height, Piece: r.piece, Bank: r.bank()}
		if r.piece == 0 {
			e.Function, e.Ordinary = r.Name, r.Name
		}
		if r.reason == "" {
			if e.Fast = r.symbol(); r.piece == 0 {
				e.Ordinary += "_ordinary"
			}
		}
		for i := range r.Blocks {
			b := &r.Blocks[i]
			e.Instructions += len(b.Code)
			if r.reason != "" || r.in[i].seen {
				block := EntryBlock{Key: b.name(), Instructions: len(b.Code)}
				for _, to := range b.Next {
					block.Next = append(block.Next, uint32(to.Label)<<24|to.PC&0xffffff)
				}
				if r.reason == "" {
					block.Stop = r.stop[i]
					block.Host = [...]string{"", "might", "does"}[r.host[i]]
				}
				e.Blocks = append(e.Blocks, block)
			}
			for j := range b.Code {
				e.PCs = append(e.PCs, b.Code[j].PC|uint32(b.Code[j].M)<<24|uint32(b.Code[j].X)<<25)
			}
			if r.reason != "" {
				continue
			}
			if r.owned(i) {
				e.Covered += len(b.Code)
				switch r.calls[i].kind {
				case callDirect:
					e.Direct++
				case callOrdinary:
					e.Runtime++
				}
			} else if r.in[i].seen {
				if e.Stops == nil {
					e.Stops = map[string]int{}
				}
				e.Stops[r.stop[i]]++
			}
		}
		out = append(out, e)
	}
	return out
}
