package gsu

import (
	"fmt"
	"io"
)

// A region starts at a normal sequential fetch with no outstanding prefix.
// Track operand selection at compile time. No CPU-specific intrinsics or
// assumptions about the cartridge's entry addresses are needed.
type operands struct {
	src, dst byte
	alt      byte
	with     bool
}

type nativeOp struct {
	edgeWrite             uint16
	stream                bool
	localRead, localWrite uint16
	instruction
	operands
	pairStart             bool
	deferFlags, localTest bool
	beforeSlot            bool
	condition             string
	slot                  bool
	delta                 int
	q15                   bool
	ram                   ramAccess
	live                  flagSet // flags this op must materialize
	deadPixel             bool    // RPIX: flush only, value proven unread
}

type regionEdge struct {
	forward, inputs uint16
	skipFlags       bool
	killCredit      int // credit needed for a proven kill, possibly beyond the immediate successor
	target          uint32
	count           int
	bulk            bool // let the span or fill helper see a live self-loop first
	plotBridge      bool // offer the span helper directly on a live self-loop
}

type region struct {
	guarded         *guardedLoop
	math            *mathPlan
	mask            *maskLoop
	pairedBranch    bool
	inRegs, outRegs uint16
	table           *jumpTable
	stream          *romStream
	tail            *loopTail
	localRegs       uint16
	late            flagSet
	lateSource      flagSource
	joins           []prefixLink
	joinAt          int
	division        *divisionLoop
	plotResumeCount int                    // credit needed to enter the body following a completed span
	evenGuard       paritySpace            // entry facts the dispatch entry checks
	evenChecks      map[uint32]paritySpace // successor facts a direct edge checks
	linked          bool
	edges           []regionEdge
	ops             []nativeOp
	exit            operands
	delayed         bool
	count           int
	end             uint32
}

func (o nativeOp) changesROMBank() bool {
	return o.op == 0xdf && o.alt == 3
}

func (o nativeOp) control() bool {
	switch op := o.op; {
	case op >= 5 && op < 16, op == 0x3c, op >= 0x98 && op <= 0x9d:
		return true
	case op == 0xaf || op == 0xff:
		return o.alt == 0
	case op == 0x1f:
		return o.with
	case op == 0x70 || op == 0xef || op >= 0x40 && op < 0x4c:
		return o.dst == 15
	}
	return false
}

// Record only supported forms. A failed match leaves every original scalar
// label available, including alternative entry points into the same bytes.
func (o nativeOp) next() (operands, bool) {
	p := o.operands
	n := o.op & 15
	switch op := o.op; {
	case op == 0, op >= 0x98 && op <= 0x9d && p.alt&1 != 0:
		return p, false
	case op >= 5 && op < 16:
		return p, true // branch does not consume ALT, WITH, TO or FROM
	case op >= 0x10 && op <= 0x1f && !p.with:
		p.dst = n
		return p, true
	case op >= 0x20 && op <= 0x2f:
		p.src, p.dst, p.with = n, n, true
		return p, true
	case op >= 0x3d && op <= 0x3f:
		p.alt |= op & 3
		p.with = false
		return p, true
	case op >= 0xb0 && op <= 0xbf && !p.with:
		p.src = n
		return p, true
	case (op == 0xaf || op == 0xff) && p.alt != 0:
		return p, false
	case p.dst == 15 && !o.control() && !(op >= 0x10 && op < 0x1f && p.with):
		// R15 destinations have non-linear prefetch semantics.
		return p, false
	}
	return operands{}, true
}

func planRegion(code []instruction, heads map[uint32]bool) *region {
	// Keep a full small scheduling quantum visible to arithmetic folding.
	// Exact region entry and all interior single-step labels remain valid.
	return planBoundedRegion(code, heads, 32)
}

func planBoundedRegion(code []instruction, heads map[uint32]bool, limit int) *region {
	var r region
	var p operands
	var branch bool
	for j, i := range code {
		// A LOOP/PLOT candidate can also be the tail of a longer loop.
		// Start it at its own label so R13 can still select a whole span.
		if j >= limit || i.hook || ((i.fillLoop || i.plotLoop) && j != 0) ||
			(j != 0 && (advance(code[j-1].pc, code[j-1].size) != i.pc || (!branch && heads[i.pc]))) {
			break
		}
		o := nativeOp{instruction: i, operands: p, slot: branch}
		after, ok := o.next()
		if !ok || (branch && (i.size != 1 || o.control())) {
			break
		}
		r.ops = append(r.ops, o)
		p = after
		if branch {
			r.delayed = true
			break
		}
		// The next R14 write can fault after a ROM bank change.
		// Close the block and revalidate the bank at the next entry.
		if o.changesROMBank() {
			break
		}
		branch = o.control()
	}
	if branch && !r.delayed {
		// No safe delay slot. Leave the transfer itself to ordinary issue.
		last := r.ops[len(r.ops)-1]
		p = last.operands
		r.ops = r.ops[:len(r.ops)-1]
	}
	// Do not strand an operand selector at the end of a scheduling
	// chunk. The next region can consume it without reconstructing a
	// dynamic prefix. Delay slots must remain attached to their transfer.
	if !r.delayed {
		for len(r.ops) > 0 && p != (operands{}) {
			p = r.ops[len(r.ops)-1].operands
			r.ops = r.ops[:len(r.ops)-1]
		}
	}
	// Tentatively keep a clean singleton between two block boundaries.
	// A split Q15 sequence still gets first refusal at its scalar label.
	if len(r.ops) == 0 || (len(r.ops) == 1 && (p != (operands{}) || r.ops[0].fused != 0)) {
		return nil
	}
	r.count = len(r.ops)
	last := r.ops[r.count-1]
	r.end = advance(last.pc, last.size)
	r.exit = p
	r.optimize()
	return &r
}

// Sign and zero are written together. Carry and overflow have independent
// lifetimes, including across instructions which only set sign and zero.
type flagSet uint8

const (
	flagSZ flagSet = 1 << iota
	flagC
	flagV
	flagAll = flagSZ | flagC | flagV
)

// Account for a fused operation by its net effect. For example, the carry
// consumed by the ROL in a Q15 multiply is internal to that sequence.
func (o nativeOp) flags() (uses, defines flagSet) {
	switch op := o.op; {
	case op == 6 || op == 7:
		return flagSZ | flagV, 0
	case op >= 8 && op <= 11:
		return flagSZ, 0
	case op == 12 || op == 13:
		return flagC, 0
	case op == 14 || op == 15:
		return flagV, 0
	case op == 4 || op == 0x97:
		return flagC, flagSZ | flagC
	case op == 3 || op == 0x96 || op == 0x9f:
		return 0, flagSZ | flagC
	case op == 0x70:
		return 0, flagAll
	case op >= 0x50 && op < 0x70:
		// ADC and SBC read C. ALT3 SUB is a comparison.
		if o.alt&1 != 0 && (op < 0x60 || o.alt != 3) {
			uses = flagC
		}
		return uses, flagAll
	case op >= 0xb0 && op < 0xc0 && o.with:
		return 0, flagSZ | flagV
	case op == 0x3c || op == 0x4d || op == 0x4f ||
		(op == 0x4c && o.alt&1 != 0) || (op >= 0x71 && op < 0x90) ||
		op == 0x95 || op == 0x9e || op >= 0xc0 && op < 0xdf ||
		(op >= 0xe0 && op < 0xef):
		return 0, flagSZ
	}
	return 0, 0
}

func (r *region) optimize() {
	out := r.ops[:0]
	for j := 0; j < len(r.ops); j++ {
		o := r.ops[j]
		// Carry an eligible FMULT[/TO]/ROL fusion into a longer region.
		// The scalar label remains available at every interior address.
		if o.fused != 0 && o.dst == 0 && o.alt&1 == 0 && j+o.fused <= len(r.ops) {
			o.q15 = true
			j += o.fused - 1
		}
		if (o.op >= 0xd0 && o.op < 0xde) || (o.op >= 0xe0 && o.op < 0xee) {
			o.delta = 1
			if o.op >= 0xe0 {
				o.delta = -1
			}
			if n := len(out); n > 0 && out[n-1].op == o.op {
				out[n-1].delta += o.delta
				continue
			}
		}
		out = append(out, o)
	}
	r.ops = out
	// A scheduling slice can expire at any region exit. A conditional
	// transfer observes flags before its slot, even if that slot kills
	// the same flags. Work backward in guest execution order.
	live := flagAll
	for j := len(r.ops) - 1; j >= 0; j-- {
		o := &r.ops[j]
		uses, defs := o.flags()
		o.live = live & defs
		live = live&^defs | uses
		// An R14 write can invoke a reader even if the next operation
		// replaces every flag. Preserve both the fresh flags visible at
		// the latch and the incoming flags that have not changed yet.
		if o.registerWrites()&(1<<14) != 0 || o.op == 0x4c && o.alt&1 != 0 && o.dst == 14 {
			early := defs
			switch {
			case o.op == 0x70:
				early = 0 // MERGE latches the result before setting any flag
			case o.op == 0xde || o.op == 0xee:
				early = 0 // INC/DEC latch before setting S/Z
			case o.op == 4:
				early &^= flagC // ROL sets carry after the latch
			case o.op >= 0xb0 && o.op < 0xc0 && o.with:
				early &^= flagV // MOVES sets overflow after the latch
			}
			o.live |= early
			live |= flagAll &^ early
		}
	}
}

// A program can save a continuation by computing R15 + immediate.
// Treat the sequential prefetch as a hint only. An incoming selector
// or a transfer through the prefix may produce a different value.
// Never add decoded roots, split ordinary bodies or predict a RAM read.
// Only a target that is also a decoded delay slot may gain a second,
// independently guarded linear entry.
func (p *Program) computedSlots() map[uint32]bool {
	if !p.layout {
		return nil
	}
	slots := make(map[uint32]bool)
	for j := 2; j < len(p.code); j++ {
		a, b, add := p.code[j-2], p.code[j-1], p.code[j]
		if add.op>>4 != 5 || add.hook || a.hook || b.hook ||
			advance(a.pc, a.size) != b.pc || advance(b.pc, b.size) != add.pc {
			continue
		}
		// FROM R15 and ALT2 may be in either order.
		if a.op == 0xbf && b.op == 0x3e || a.op == 0x3e && b.op == 0xbf {
			slots[advance(add.pc, add.size+int(add.op&15))] = true
		}
	}
	return slots
}

// Branch targets and LINK returns are profitable entries in their own
// right. Computed entries remain legal even when a target was not inferred.
func (p *Program) plan(entries []uint32) {
	heads := map[uint32]bool{}
	for _, pc := range entries {
		heads[pc] = true
	}
	loopHeads := map[uint32]bool{}
	indirect := map[uint32]bool{}
	for j, i := range p.code {
		next := advance(i.pc, i.size)
		// WITH R15, TO R13 copies the sequential fetch address. Even
		// if the pair is reached non-linearly, this is just a split hint.
		if j > 0 && i.op == 0x1d && p.code[j-1].op == 0x2f && advance(p.code[j-1].pc, 1) == i.pc {
			heads[next] = true
			loopHeads[next] = true
		}
		if i.op == 0xfd || i.op == 0xad {
			address := i.literal
			if i.op == 0xad {
				address = uint16(int8(address))
			}
			heads[i.pc&0xff0000|uint32(address)] = true
		}
		switch {
		case i.op == 0x3c || (i.op >= 0x98 && i.op <= 0x9d) || i.op == 0x1f:
			indirect[i.pc] = true
		case i.op >= 5 && i.op <= 15:
			heads[advance(next, int(int8(i.literal)))] = true
		case i.op == 0xff:
			heads[i.pc&0xff0000|uint32(i.literal)] = true
		case i.op == 0xaf:
			heads[i.pc&0xff0000|uint32(uint16(int8(i.literal)))] = true
		case i.op >= 0x91 && i.op <= 0x94:
			heads[advance(next, int(i.op&15))] = true
		}
	}
	install := func(r *region) {
		r.planRAM(&p.Report)
		p.regions[r.ops[0].pc] = r
		p.Report.Regions++
		p.Report.RegionInstructions += r.count
		if r.delayed {
			p.Report.DelayedExits++
			// Include the actual transfer site for a resolved R15 write,
			// in addition to any prefix that selected the destination.
			transfer := r.ops[len(r.ops)-2]
			if transfer.op == 0x70 || transfer.op == 0xef || transfer.op >= 0x40 && transfer.op < 0x4c {
				indirect[transfer.pc] = true
			}
		}
	}
	computed := p.computedSlots()
	slots := make(map[uint32]bool)
	var singles []*region
	for j := 0; j < len(p.code); {
		// A grant can end immediately after a fill's store. Keep the
		// ordinary INC/LOOP/INC restart path even when the store is
		// itself eligible for a second native entry below.
		if p.code[j].fillLoop {
			j++
			continue
		}
		r := planRegion(p.code[j:], heads)
		if r == nil {
			j++
			continue
		}
		if r.count == 1 {
			singles = append(singles, r)
			j++
			continue
		}
		if p.Report.Math != nil {
			r = p.Report.Math.extend(r, p.code[j:], heads)
		}
		install(r)
		if r.delayed {
			pc := r.ops[len(r.ops)-1].pc
			if heads[pc] || computed[pc] {
				slots[pc] = true
			}
		}
		j += r.count
	}
	// A target inside a delay slot has two meanings. The transfer
	// still executes the slot with its prefetched target and selectors.
	// A clean direct arrival starts over with ordinary sequential fetch.
	// Likewise STW/INC/LOOP/INC can be the tail of a larger loop when
	// R13 points elsewhere. Plan from the original instruction stream,
	// never from the parent region's specialized operations. Limit the
	// overlap to one short slice, preserving every scalar/hook exit.
	for j, i := range p.code {
		if !slots[i.pc] && !i.fillLoop {
			continue
		}
		// A computed arrival can precede a long compiled body. Prefer
		// a normal singleton edge over a truncated clone that strands
		// execution in the middle of that body.
		if computed[i.pc] && !heads[i.pc] && !i.fillLoop {
			if next := p.regions[advance(i.pc, i.size)]; next != nil && next.count >= sliceLimit {
				if single := planRegion(p.code[j:j+1], nil); single != nil {
					singles = append(singles, single)
					continue
				}
			}
		}
		r := planRegion(p.code[j:min(j+sliceLimit, len(p.code))], nil)
		if r == nil || r.count < 2 {
			continue
		}
		install(r)
		p.Report.AlternateRegions++
		p.Report.AlternateInstructions += r.count
	}
	p.placePages(loopHeads)
	if p.cluster && p.usesIndex(p.bias) {
		p.owners = p.clusterPages(loopHeads)
	}
	var returns map[uint32][]uint32
	if p.layout {
		returns = p.returnTargets(loopHeads)
		p.regionLayout(loopHeads, returns)
	}
	if len(p.owners) != 0 && !p.fine {
		var last uint32
		for j, op := range p.code {
			slot := p.dispatch(op.pc)
			if j == 0 || slot != last {
				if owner, ok := p.owners[slot]; ok {
					p.Report.DispatchPairs = append(p.Report.DispatchPairs, [2]uint32{owner, slot})
				}
			}
			last = slot
		}
	}
	// Add only singletons that can directly enter a compiled successor.
	// Work backwards so adjacent short blocks can chain too. Sequential
	// wrap always leaves the current dispatch group.
	for j := len(singles) - 1; j >= 0; j-- {
		r := singles[j]
		pc := r.ops[0].pc
		if p.regions[r.end] != nil && p.group(pc) == p.group(r.end) {
			p.regions[pc] = r
			p.Report.Regions++
			p.Report.RegionInstructions++
		}
	}
	for _, i := range p.code {
		if indirect[i.pc] {
			p.Report.IndirectSites = append(p.Report.IndirectSites, i.pc)
		}
	}
	p.linkRegions(loopHeads)
	if p.layout {
		p.Report.GuardedReturns = p.linkReturns(returns)
	}
}

// Direct edges execute in the same C page. Only enter the next body if
// the predecessor already established all of its entry invariants, including
// a clean selector, and the next entire region still fits this slice.
// LOOP's live R13 is checked against a nearby candidate, never assumed.
func (p *Program) linkRegions(loopHeads map[uint32]bool) {
	p.visitSuccessors(loopHeads, func(pc, target uint32) {
		r := p.regions[pc]
		to := p.regions[target]
		if to == nil || p.group(target) != p.group(pc) {
			return
		}
		for _, e := range r.edges {
			if e.target == target {
				return
			}
		}
		edge := regionEdge{target: target, count: to.count, bulk: to.ops[0].plotLoop || to.ops[0].fillLoop}
		// A LOOP/PLOT tail can also be a self-contained span. Require
		// both sides to be ordinary entries in this C page. Keep
		// first refusal for hooks and any following bulk operation.
		if to.ops[0].plotLoop && to.count == 2 && p.group(to.end) == p.group(target) {
			after := p.regions[to.end]
			if after != nil && !after.ops[0].plotLoop && !after.ops[0].fillLoop {
				edge.plotBridge = true
				to.plotResumeCount = after.count
				after.linked = true
			}
		}
		r.edges = append(r.edges, edge)
		to.linked = true
		p.Report.DirectEdges++
	})
}

func (p *Program) visitSuccessors(loopHeads map[uint32]bool, visit func(from, to uint32)) {
	var loop uint32
	var known bool
	for _, i := range p.code {
		if loopHeads[i.pc] {
			loop, known = i.pc, true
		}
		r := p.regions[i.pc]
		if r == nil || r.exit != (operands{}) {
			continue
		}
		link := func(target uint32) { visit(i.pc, target) }
		if !r.delayed {
			link(r.end)
			continue
		}
		transfer := r.ops[len(r.ops)-2]
		switch op := transfer.op; {
		case op < 16:
			link(advance(transfer.pc, 2+int(int8(transfer.literal))))
			if op != 5 {
				link(r.end)
			}
		case op == 0x3c:
			if known && loop>>16 == i.pc>>16 {
				link(loop)
			}
			link(r.end)
		case op == 0xaf:
			link((transfer.pc & 0xff0000) | uint32(uint16(int8(transfer.literal))))
		case op == 0xff:
			link((transfer.pc & 0xff0000) | uint32(transfer.literal))
		}
	}
}

func (r *region) emit(w io.Writer) {
	fmt.Fprintf(w, "        if (left >= %d && fx_linear(g)%s) {\n", r.count, r.evenCondition())
	r.emitBody(w)
	fmt.Fprintln(w, "        }")
}

func (r *region) emitBody(w io.Writer) {
	if r.linked {
		if r.inRegs != 0 {
			// All incoming links may have bypassed the ordinary entry.
			fmt.Fprintf(w, "            goto block_%02x;\n", r.ops[0].pc)
		}
		fmt.Fprintf(w, "        block_%02x: ;\n", r.ops[0].pc)
	}
	if r.mask != nil {
		r.mask.emit(w, r.ops[0].pc)
	}
	if r.stream != nil {
		r.stream.emit(w)
	}
	if r.tail != nil {
		r.tail.emit(w)
	}
	if r.division != nil {
		r.division.emit(w, r.ops[0].pc)
	}
	r.declareLocals(w)
	r.receive(w)
	if r.guarded != nil {
		r.guarded.emit(w, r.inRegs)
	}
	fmt.Fprintf(w, "            SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_REGION, %d);\n", r.ops[0].pc, r.count)
	if r.math != nil && r.math.wide {
		fmt.Fprintf(w, "            SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_MATH, 0);\n", r.ops[0].pc)
	}
	fetch := r.prefetch()
	for j := 0; j < len(r.ops); {
		if j > 0 && j == r.joinAt {
			fmt.Fprintf(w, "        joined_%02x: ;\n", r.ops[0].pc)
		}
		if n := r.emitROMPair(w, j); n != 0 {
			j += n
			continue
		}
		r.emitOperation(w, j, fetch.value)
		j++
	}
	for _, link := range r.joins {
		link.emit(w, r.count, fetch.guard(link.target))
	}
	if r.exit.src != 0 {
		fmt.Fprintf(w, "            g->src = %d;\n", r.exit.src)
	}
	if r.exit.dst != 0 {
		fmt.Fprintf(w, "            g->dst = %d;\n", r.exit.dst)
	}
	flags := unsignedPrefix(r.exit)
	if flags != 0 {
		fmt.Fprintf(w, "            g->sfr |= 0x%x;\n", flags)
	}
	if r.late != 0 {
		r.emitEdges(w, true, fetch)
		r.emitLateFlags(w)
	}
	r.emitEdges(w, false, fetch)
	r.publish(w, 0)
	if r.delayed {
		if r.table != nil {
			r.table.emit(w, r.count)
		}
		bank := r.ops[0].pc & 0xff0000
		fmt.Fprintf(w, "            fx_next(g, 0x%06xu | %s);\n", bank, fetch.value)
	} else {
		fmt.Fprintf(w, "            fx_next(g, 0x%06xu);\n", r.end)
	}
	fmt.Fprintf(w, "            left -= %d; break;\n", r.count)
}

func (r *region) emitLateFlags(w io.Writer) {
	switch r.lateSource {
	case byteFlags:
		fmt.Fprintln(w, "            fx_sz8(g, pending_value);")
	case moveFlags:
		fmt.Fprintln(w, "            fx_sz(g, pending_value);")
		fmt.Fprintln(w, "            fx_flag(g, SR_GSU_V, pending_value & 128);")
	case sumFlags:
		fmt.Fprintln(w, "            (void)fx_sum16(g, pending_x, pending_y, pending_c);")
	default:
		fmt.Fprintln(w, "            fx_sz(g, pending_value);")
	}
}

// A relative transfer has two static addresses. Capture its decision
// before the delay slot, then use that boolean directly on native edges.
// Materialize the 16-bit address only for a slot that actually reads R15
// or when returning to dispatch. Other delayed transfers snapshot their
// dynamic target before the slot as usual.
type prefetchPlan struct {
	value       string
	taken, fall uint32
	dynamic     bool
}

func (r *region) prefetch() prefetchPlan {
	if !r.delayed {
		return prefetchPlan{}
	}
	o := r.ops[len(r.ops)-2]
	if o.op < 5 || o.op > 15 {
		return prefetchPlan{value: "next", dynamic: true}
	}
	taken := advance(o.pc, 2+int(int8(o.literal)))
	if o.op == 5 || taken == r.end {
		return prefetchPlan{value: fmt.Sprintf("0x%04x", uint16(taken))}
	}
	return prefetchPlan{
		value: fmt.Sprintf("(taken ? 0x%04x : 0x%04x)", uint16(taken), uint16(r.end)),
		taken: taken, fall: r.end,
	}
}

func (f prefetchPlan) guard(target uint32) string {
	if f.dynamic {
		return fmt.Sprintf("next == 0x%04x && ", uint16(target))
	}
	if f.taken == f.fall {
		return "" // sequential, unconditional, or both arms converge
	}
	if target == f.taken {
		return "taken && "
	}
	if target == f.fall {
		return "!taken && "
	}
	panic("relative branch edge outside static targets")
}

func (r *region) emitEdges(w io.Writer, skip bool, fetch prefetchPlan) {
	if r.pairedBranch && (skip || r.late == 0) {
		r.emitPairedBranch(w, fetch)
		return
	}
	for _, e := range r.edges {
		// When the slice covers the next region but not the full proof,
		// publish the flags and retain the ordinary direct edge.
		credit := e.count
		if skip {
			if !e.skipFlags {
				continue
			}
			credit = e.killCredit
		} else if e.skipFlags && e.killCredit == e.count {
			continue
		}
		fmt.Fprint(w, "            if (", fetch.guard(e.target), r.evenCheck(e.target))
		// ROMB (including in a delay slot) invalidates only the ROMBR
		// part of fx_linear. Recheck it before any direct continuation.
		// An invalid bank is legal until a latch consumes it, so let
		// ordinary dispatch publish PC/R15 and issue that exact fault.
		if r.ops[len(r.ops)-1].changesROMBank() {
			fmt.Fprint(w, "g->rombr < 0x60 && ")
		}
		if e.plotBridge {
			// Only a self-loop enters the span helper. Restore the PC
			// and prefetch it validates, and charge the predecessor once.
			// A different R13 still takes the native single-iteration tail.
			fmt.Fprintf(w, "left >= %d) {\n                left -= %d;\n", r.count+credit, r.count)
			r.publish(w, 0)
			fmt.Fprintf(w, "                if (g->r[13] == 0x%04x) { fx_next(g, 0x%06xu); goto span_%02x; }\n", uint16(e.target), e.target, e.target)
			fmt.Fprintf(w, "                goto block_%02x;\n            }\n", e.target)
			continue
		}
		if e.bulk {
			// Other self-loops dispatch normally so the bulk helper
			// sees the entire remaining budget.
			fmt.Fprintf(w, "g->r[13] != 0x%04x && ", uint16(e.target))
		}
		if r.outRegs != 0 {
			fmt.Fprintf(w, "left >= %d) { left -= %d;\n", r.count+credit, r.count)
			r.transfer(w, e)
			fmt.Fprintln(w, "            }")
		} else {
			fmt.Fprintf(w, "left >= %d) { left -= %d; goto block_%02x; }\n", r.count+credit, r.count, e.target)
		}
	}
}

func unsignedPrefix(p operands) uint16 {
	flags := uint16(p.alt) << 8
	if p.with {
		flags |= 0x1000
	}
	return flags
}

func (o nativeOp) getByte(src string) string {
	value := "g->romdr"
	if o.stream {
		value = "stream_byte"
	}
	switch o.alt {
	case 1:
		return "(" + value + " << 8) | (" + src + " & 255)"
	case 2:
		return value + " | (" + src + " & 0xff00)"
	case 3:
		return "(uint16_t)fx_signed8(" + value + ")"
	default:
		return value
	}
}

// Every planned path uses the same lowering with its own proof. Edge
// forwarding may have changed the source of the skipped definition.
func (r *region) emitOperation(w io.Writer, j int, slotPC string) {
	var action mathAction
	if r.math != nil {
		action = r.math.actions[j]
	}
	o := r.ops[j]
	if action.kind == scaledHigh {
		o.localRead = r.ops[action.term].localRead
	}
	var chain []nativeOp
	if action.kind == signedFold {
		chain = r.ops[action.term : j+1]
		o.localRead = chain[0].localRead
	}
	o.emitValue(w, slotPC, action, chain)
}

func (o nativeOp) emit(w io.Writer) {
	o.emitAt(w, "next")
}

func (o nativeOp) emitAt(w io.Writer, slotPC string) {
	o.emitValue(w, slotPC, mathAction{}, nil)
}
func (o nativeOp) emitValue(w io.Writer, slotPC string, action mathAction, chain []nativeOp) {
	line := func(f string, a ...any) { fmt.Fprintf(w, "            "+f+"\n", a...) }
	num := func(v int) string { return fmt.Sprintf("0x%04x", uint16(v)) }
	pc := num(int(o.pc) + o.size)
	if o.slot {
		pc = slotPC
	}
	reg := func(n byte) string {
		if n == 15 {
			return pc
		}
		if o.localRead&(1<<n) != 0 {
			return fmt.Sprintf("tmp%d", n)
		}
		return fmt.Sprintf("g->r[%d]", n)
	}
	result := func(n byte) string {
		if o.localWrite&(1<<n) != 0 {
			return fmt.Sprintf("tmp%d", n)
		}
		return fmt.Sprintf("g->r[%d]", n)
	}
	if o.beforeSlot {
		// Keep the pre-slot test separate from a possibly deferred slot result.
		// The receiver is a copy. Leave liveness intact for other planning.
		o.live &^= flagSZ
	}
	signZero := func(value string) {
		if o.beforeSlot {
			line("uint16_t branch_value = %s;", value)
		} else if o.deferFlags {
			line("uint16_t pending_value = %s;", value)
		} else if o.live&flagSZ != 0 {
			if o.flagSource() == byteFlags {
				line("fx_sz8(g, %s);", value)
			} else {
				line("fx_sz(g, %s);", value)
			}
		}
	}
	put := func(d byte, value string, sz bool) {
		if d == 15 {
			panic("unresolved write to instruction pointer")
		}
		line("%s = (uint16_t)(%s);", result(d), value)
		if sz {
			signZero(result(d))
		}
		if (o.localWrite&^o.edgeWrite)&(1<<d) != 0 {
			// An overwritten value can be dead even when its computation must
			// retain flags or memory effects. Avoid unused-but-set diagnostics.
			line("SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_LOCAL, 0);", o.pc)
			line("(void)%s;", result(d))
		}
		if d == 14 && !o.pairStart {
			line("g->romdr = sr_gsu_linear_rom(g);")
		}
	}
	op, n := o.op, o.op&15
	src, other := reg(o.src), reg(n)
	a, b := o.alt&1 != 0, o.alt&2 != 0
	if b {
		other = num(int(n))
	}
	if action.kind == signedFold {
		src, other = signedOperands(w, chain, reg)
	} else if action.kind != 0 {
		action.emit(w, o, reg, put)
		return
	}
	if o.q15 {
		if o.localWrite != 0 || o.localRead&(1<<6) != 0 {
			line("{")
			line("uint32_t product = sr_product16(%s, %s);", src, reg(6))
			if o.dest != 0 {
				put(0, "product >> 16", false)
			}
			put(byte(o.dest), "sr_product_q15(product)", true)
			if o.live&flagC != 0 {
				line("fx_flag(g, SR_GSU_C, product >> 31);")
			}
			line("}")
			return
		}
		if o.live == 0 {
			line("(void)fx_q15_registers(g, %s, %d);", src, o.dest)
		} else {
			line("fx_q15_value(g, %s, %d);", src, o.dest)
		}
		return
	}
	if op == 0x70 {
		// MERGE ignores FROM and ALT. Snapshot both inputs before an
		// aliased write. A write to R14 must latch before flag changes,
		// and R15 holds a computed target across the delay slot.
		value := "merged"
		if o.dst == 15 {
			value = "next"
		} else {
			line("{")
		}
		line("uint16_t %s = fx_merge_value(%s, %s);", value, reg(7), reg(8))
		if o.dst != 15 {
			put(o.dst, value, false)
		}
		if o.live != 0 {
			line("fx_merge_flags(g, %s, %t, %t, %t);", value, o.live&flagSZ != 0, o.live&flagC != 0, o.live&flagV != 0)
		}
		if o.dst != 15 {
			line("}")
		}
		return
	}
	if o.control() {
		// A slot may replace the flags or the target register. For a
		// static branch only its decision must survive the slot.
		switch {
		case op == 5:
			// BRA has a single known target.
		case op < 16:
			condition := branchCondition(op)
			if o.localTest {
				condition = o.condition
			}
			line("const bool taken = (%s);", condition)
			if int8(o.literal) == 1 {
				// Both fetch addresses coincide. Keep a local flag result
				// referenced even when the branch itself disappears.
				line("(void)taken;")
			}
		case op == 0x3c:
			line("uint16_t next = --g->r[12] ? g->r[13] : %d;", uint16(o.pc+2))
			signZero("g->r[12]")
		case op == 0x1f:
			line("uint16_t next = %s;", src)
		case op == 0xef:
			line("uint16_t next = %s;", o.getByte(src))
		case op >= 0x40 && op < 0x4c:
			line("uint16_t next = %s;", o.load(w, reg(n), a, reg))
		case op == 0xaf:
			line("uint16_t next = %s;", num(int(int8(o.literal))))
		case op == 0xff:
			line("uint16_t next = %s;", num(int(o.literal)))
		default:
			line("uint16_t next = %s;", reg(n))
		}
		return
	}

	switch {
	case op == 1:
	case op == 2:
		line("g->cbr = %s & 0xfff0;", pc)
	case op == 4 && o.dst == 14:
		// ROL publishes S/Z before the latch but carry afterwards.
		// Capture the input first in case R14 is also the source.
		line("{")
		line("uint16_t input = %s;", src)
		put(14, "(input << 1) | fx_c(g)", true)
		if o.live&flagC != 0 {
			line("fx_flag(g, SR_GSU_C, input & 0x8000);")
		}
		line("}")
	case op == 3 || op == 4 || op == 0x96 || op == 0x97:
		// Without a live flag result an ordinary shift suffices. Even
		// then ROL and ROR consume the previous carry.
		if o.live == 0 {
			var val string
			switch op {
			case 3:
				val = src + " >> 1"
			case 4:
				val = "(" + src + " << 1) | fx_c(g)"
			case 0x96:
				val = "((" + src + " >> 1) | (" + src + " & 0x8000))"
				if a {
					val += " + (" + src + " == 0xffff)"
				}
			case 0x97:
				val = "(" + src + " >> 1) | (fx_c(g) << 15)"
			}
			put(o.dst, val, false)
			return
		}
		// Shift helpers consume the original source before changing carry.
		kind := map[byte]int{3: 0, 4: 1, 0x96: 2, 0x97: 3}[op]
		if op == 0x96 && a {
			kind = 4
		}
		put(o.dst, fmt.Sprintf("fx_shift16(g, %s, %d)", src, kind), false)
	case op < 0x20:
		if o.with {
			put(n, src, false)
		}
	case op < 0x30 || (op >= 0x3d && op < 0x40):
		// Operand selection is already folded into its consumer.
	case op < 0x3c || op == 0x90:
		addr := reg(n)
		if op == 0x90 {
			addr = o.ram.latch()
			a = false
		}
		o.store(w, addr, src, a)
	case op < 0x4c:
		put(o.dst, o.load(w, reg(n), a, reg), false)
	case op == 0x4c:
		if a && o.deadPixel {
			line("sr_gsu_flush_pixels(g);")
		} else if a {
			put(o.dst, "sr_gsu_rpix(g)", true)
		} else {
			line("sr_gsu_plot(g); ++g->r[1];")
		}
	case op == 0x4d:
		put(o.dst, fmt.Sprintf("(%s << 8) | (%s >> 8)", src, src), true)
	case op == 0x4e:
		if a {
			line("g->por = %s & 31;", src)
		} else {
			line("sr_gsu_color(g, (uint8_t)%s);", src)
		}
	case op == 0x4f:
		put(o.dst, "~"+src, true)
	case op < 0x70:
		carry := "0"
		if op >= 0x60 {
			if a {
				other = reg(n)
			}
			carry = "1"
			if a && !b {
				carry = "fx_c(g)"
			}
		} else if a {
			carry = "fx_c(g)"
		}
		compare := op >= 0x60 && a && b
		if o.live&(flagC|flagV) == 0 {
			if !compare || o.live != 0 || o.beforeSlot {
				// Use a plain wrapping add or subtract. A dead compare
				// has no destination and can disappear entirely.
				expr := src + " + " + other
				if op >= 0x60 {
					expr = src + " - " + other
					if carry != "1" {
						expr += " - !fx_c(g)"
					}
				} else if carry != "0" {
					expr += " + " + carry
				}
				if compare {
					signZero("(uint16_t)(" + expr + ")")
				} else {
					put(o.dst, expr, true)
				}
			}
			return
		}
		if op >= 0x60 {
			other = "(uint16_t)~" + other
		}
		if o.deferFlags {
			line("uint16_t pending_x = %s, pending_y = %s;", src, other)
			line("unsigned pending_c = %s;", carry)
			line("uint32_t pending_sum = (uint32_t)pending_x + pending_y + pending_c;")
			line("uint16_t pending_value = (uint16_t)pending_sum;")
			if !compare {
				put(o.dst, "pending_value", false)
			} else {
				line("(void)pending_value;")
			}
			return
		}
		helper := "fx_sum16"
		if o.live&flagSZ == 0 {
			if o.live == flagC {
				helper = "fx_sum_c"
			} else {
				helper = "fx_sum_cv"
			}
		}
		sum := fmt.Sprintf("%s(g, %s, %s, %s)", helper, src, other, carry)
		if compare {
			if o.beforeSlot {
				signZero(sum)
			} else {
				line("(void)%s;", sum)
			}
		} else {
			put(o.dst, sum, o.beforeSlot)
		}
	case op < 0x80:
		if a {
			other = "~" + other
		}
		put(o.dst, src+" & "+other, true)
	case op < 0x90:
		if a {
			put(o.dst, fmt.Sprintf("(uint8_t)%s * (uint8_t)%s", src, other), true)
		} else {
			put(o.dst, fmt.Sprintf("fx_signed8((uint8_t)%s) * fx_signed8((uint8_t)%s)", src, other), true)
		}
	case op <= 0x94:
		put(11, fmt.Sprintf("%s + %d", pc, n), false)
	case op == 0x95:
		put(o.dst, "fx_signed8((uint8_t)"+src+")", true)
	case op == 0x9e || op == 0xc0:
		if op == 0xc0 {
			src = "(" + src + " >> 8)"
		}
		put(o.dst, "(uint8_t)"+src, true)
	case op == 0x9f:
		if o.live == 0 {
			put(o.dst, fmt.Sprintf("fx_multiply(g, %s, %t) >> 16", src, a), false)
		} else {
			put(o.dst, fmt.Sprintf("fx_product(g, %s, %t)", src, a), false)
		}
	case op < 0xb0 || op >= 0xf0:
		arg := int(o.literal)
		if a || b {
			if op < 0xb0 {
				arg *= 2
			}
			if a {
				put(n, o.load(w, num(arg), false, reg), false)
			} else {
				o.store(w, num(arg), reg(n), false)
			}
		} else {
			if op < 0xb0 {
				arg = int(int8(o.literal))
			}
			put(n, num(arg), false)
		}
	case op < 0xc0:
		if o.with {
			put(o.dst, reg(n), true)
			if !o.deferFlags && o.live&flagV != 0 {
				line("fx_flag(g, SR_GSU_V, %s & 128);", result(o.dst))
			}
		}
	case op < 0xd0:
		sign := " | "
		if a {
			sign = " ^ "
		}
		put(o.dst, src+sign+other, true)
	case op == 0xdf:
		if !b {
			line("sr_gsu_color(g, g->romdr);")
		} else if a {
			line("g->rombr = %s & 127;", src)
		} else {
			line("g->rambr = %s & 1;", src)
			line("ram_bank = fx_ram_bank(g);")
		}
	case op == 0xef:
		put(o.dst, o.getByte(src), false)
	case op < 0xef:
		delta := o.delta
		if op == 0xde {
			delta = 1
		} else if op == 0xee {
			delta = -1
		}
		// INC/DEC differ from value-producing operations. The ROM
		// latch observes the previous S/Z, even in a branch slot.
		put(n, fmt.Sprintf("%s %+d", reg(n), delta), false)
		signZero(result(n))
	default:
		panic("unsupported GSU region instruction")
	}
}
