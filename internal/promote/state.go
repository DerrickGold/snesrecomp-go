package promote

import (
	"fmt"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// owned reports a block this body executes itself.
func (r *routine) owned(i int) bool { return r.in[i].seen && r.stop[i] == "" }

type access struct{ use, def state }

// accesses lists each operation's cached-state use and definition in order.
func (r *routine) accesses(i int) (list []access) {
	f := r.checked(i)
	r.run(i, &f, func(_ *Instr, raw ir.Op, _ *facts, m, x uint8) {
		use, def, _ := effects(raw, m, x)
		list = append(list, access{use, def})
	})
	if r.narrows(i) {
		list = append(list, access{sX | sY, sX | sY})
	}
	if t := r.Blocks[i].Table; t != nil {
		index := sX
		if t.UseY {
			index = sY
		}
		list = append([]access{{use: index}}, list...)
	}
	if g := r.guards[i]; g[0].on || g[1].on {
		test := state(0)
		if g[0].on {
			test |= sX
		}
		if g[1].on {
			test |= sY
		}
		list = append([]access{{use: test}}, list...)
	}
	return list
}

// narrows reports a PLP that takes both index registers from sixteen bits to
// eight. Their high halves are cleared, which CpuState has to learn about.
func (r *routine) narrows(i int) bool {
	b := &r.Blocks[i]
	return b.pullsP() && b.last().X == 0 && b.Next[0].X != 0
}

// opens marks a routine that needs its own activation, and remembers why.
func (r *routine) opens(yes bool, why string) {
	if yes && !r.open {
		r.open, r.why = true, why
	}
}

func (r *routine) summarize() {
	r.exits = map[[2]uint8]bool{}
	// The runtime reads the return frame, so it does not count here. A main
	// loop can sit at the very top of the stack without one.
	r.above, r.height = 0, 1
	r.opens(r.popped, "popped")
	r.selectReturns()
	for i := range r.Blocks {
		if !r.in[i].seen {
			continue
		}
		if r.stop[i] != "" {
			r.opens(r.stop[i] != unreached && r.stop[i] != otherWidths, "stop "+r.stop[i])
			continue
		}
		b := &r.Blocks[i]
		// The host sees the callers' registers at both, and those keep theirs
		// to themselves across a direct call.
		r.opens(b.movesStack(), "moves S")
		r.opens(r.yields(i), "yield")
		r.opens(b.Poll != "" && !b.PollsDevice, "poll")
		want := r.demand(i, r.guarded(i))
		r.needDB = r.needDB || want&checkDB != 0 && r.in[i].entryDB
		r.needD = r.needD || want&checkD != 0 && r.in[i].entryD
		f := r.checked(i)
		m, x := r.run(i, &f, func(_ *Instr, raw ir.Op, at *facts, m, x uint8) {
			_, def, _ := effects(raw, m, x)
			r.writes |= def
			switch op := raw.(type) {
			case ir.PullReg:
				r.writesDB = r.writesDB || op.Reg == ir.DB
				r.writesD = r.writesD || op.Reg == ir.D
			case ir.PushReg:
				r.needPB = r.needPB || op.Reg == ir.PB
			case ir.Transfer:
				r.writesD = r.writesD || op.Destination == ir.D
			case ir.BlockMove:
				r.writesDB = true
			}
			if at.free {
				return // the blocks test their own pointer
			}
			r.low = max(r.low, at.depth)
			if seg, width, ok := operand(raw); ok {
				if inner, ok := pointer(seg); ok {
					seg, width = inner, 2
				}
				if seg.Kind == ir.Stack {
					r.above = max(r.above, int(seg.Offset)-at.depth+width-1)
				}
			}
			if op, ok := raw.(ir.PullReg); ok {
				bytes := 1
				if op.Reg == ir.D || op.Reg == ir.A && m == 0 || (op.Reg == ir.X || op.Reg == ir.Y) && x == 0 {
					bytes = 2
				}
				r.above = max(r.above, bytes-at.depth)
			}
		})
		if r.narrows(i) {
			r.writes |= sX | sY
		}
		r.low = max(r.low, f.depth)
		switch r.leaves[i] {
		case leaveReturn:
			r.exits[[2]uint8{m, x}] = true
			if r.returns == 0 {
				r.returns = b.last().PC
			}
		case leaveFrame, leaveIndirect, leaveTable, leaveInterrupt:
			r.opens(true, [...]string{leaveFrame: "frame", leaveIndirect: "indirect jump", leaveTable: "table jump", leaveInterrupt: "interrupt"}[r.leaves[i]])
		}
		for _, t := range r.tails[i] {
			switch {
			case t.target == nil:
			case !t.direct:
				r.opens(true, fmt.Sprintf("tail %06x", t.target.Key.Address))
				if t.light {
					r.needDB = r.needDB || t.target.needDB && r.in[i].entryDB
					r.needD = r.needD || t.target.needD && r.in[i].entryD
					r.needPB = r.needPB || t.target.needPB && !t.long
					r.low, r.above = max(r.low, f.depth+t.target.low), max(r.above, t.target.above-f.depth)
				}
			case t.piece:
				r.adopt(t.target, r.in[i])
				r.opens(t.target.open, t.target.why)
				r.needPB = r.needPB || t.target.needPB
				r.movesPB = r.movesPB || t.target.movesPB
				r.height = max(r.height, t.target.height)
			default:
				r.adopt(t.target, r.in[i])
				r.height = max(r.height, t.target.height+1)
				// The ordinary body looks its target up in the live bank.
				r.needPB = r.needPB || !t.long
				r.movesPB = r.movesPB || t.long || t.target.movesPB
			}
		}
		c := r.calls[i]
		if c.kind == callNone {
			continue
		}
		bytes := 2
		if c.op.Long {
			bytes = 3
		}
		r.low = max(r.low, f.depth+bytes)
		if c.kind != callDirect && (c.kind != callTable || !c.direct(b.Table)) {
			why := "indexed call"
			if c.kind == callTable {
				why = "table call"
			} else if c.op.Target != nil {
				why = fmt.Sprintf("call %06x", *c.op.Target)
			}
			r.opens(true, why)
		}
		for _, t := range append([]*routine{c.target}, c.targets...) {
			if t == nil {
				continue
			}
			r.needPB = r.needPB || c.op.Long || t.needPB
			r.low = max(r.low, f.depth+bytes+t.low)
			r.above = max(r.above, t.above-bytes-f.depth)
			if c.kind == callOpen || (c.kind == callTable && t == c.target) {
				continue // it can change anything, and stops on its own
			}
			r.writes |= t.writes
			r.writesDB, r.writesD = r.writesDB || t.writesDB, r.writesD || t.writesD
			r.height = max(r.height, t.height+1)
		}
	}
	if r.writes&(sA|sB) != 0 {
		// Callers reload both halves together, whatever width they run at.
		r.writes |= sA | sB
	}
}

// selectReturns keeps RTS or RTL as this body's plain return. The other kind,
// if it occurs at all, goes through the runtime like any unusual frame.
func (r *routine) selectReturns() {
	short, long := 0, 0
	count := func(isLong bool) {
		if isLong {
			long++
		} else {
			short++
		}
	}
	for i := range r.Blocks {
		if !r.owned(i) {
			continue
		}
		if ret, ok := r.Blocks[i].ret(); ok && r.leaves[i] == leaveReturn {
			count(ret.Long)
		}
		for _, t := range r.tails[i] {
			if t.target != nil && t.direct {
				count(t.target.long)
			}
		}
	}
	r.long = long > short
	r.short = !r.long
	for i := range r.Blocks {
		if !r.owned(i) {
			continue
		}
		if ret, ok := r.Blocks[i].ret(); ok && r.leaves[i] == leaveReturn && ret.Long != r.long {
			r.leaves[i] = leaveFrame
		}
		for e := range r.tails[i] {
			if t := &r.tails[i][e]; t.target != nil && (t.target.long != r.long || t.long && !r.long) {
				t.direct = false
			}
		}
	}
}

// adopt merges the summary of a body that finishes this routine's work.
func (r *routine) adopt(t *routine, at facts) {
	for exit := range t.exits {
		r.exits[exit] = true
	}
	if r.returns == 0 {
		r.returns = t.returns
	}
	r.needDB, r.needD = r.needDB || t.needDB && at.entryDB, r.needD || t.needD && at.entryD
	r.writes |= t.writes
	r.writesDB, r.writesD = r.writesDB || t.writesDB, r.writesD || t.writesD
	r.low, r.above = max(r.low, t.low), max(r.above, t.above)
}

// solveDirty finds which locals may be newer than CpuState, and the widths
// CpuState itself holds.
func (r *routine) solveDirty() {
	n := len(r.Blocks)
	r.dirty, r.widths = make([]state, n), make([]int8, n)
	seen := make([]bool, n)
	seen[r.Entry] = true
	b := &r.Blocks[r.Entry]
	r.widths[r.Entry] = int8(b.M<<1 | b.X)
	for changed := true; changed; {
		changed = false
		for i := range r.Blocks {
			if !seen[i] || !r.owned(i) {
				continue
			}
			d := r.after(i)
			for _, e := range r.Blocks[i].Next {
				t := e.Target
				if t < 0 || !r.in[t].seen {
					continue
				}
				w, d := r.widths[i], d
				if r.calls[i].kind != callNone {
					w = int8(e.M<<1 | e.X)
				}
				if r.waits(i, e) {
					w, d = int8(e.M<<1|e.X), 0
				}
				nd, nw := r.dirty[t]|d, r.widths[t]
				if !seen[t] {
					nw = w
				} else if nw != w {
					nw = -1
				}
				if !seen[t] || nd != r.dirty[t] || nw != r.widths[t] {
					seen[t], r.dirty[t], r.widths[t], changed = true, nd, nw, true
				}
			}
		}
	}
}

// end returns what is dirty after a block's own operations.
func (r *routine) end(i int) state {
	d := r.dirty[i]
	for _, a := range r.accesses(i) {
		d |= a.def
	}
	return d
}

// after includes the effect of the call that ends the block, if any. Every
// call leaves the widths it returned with in CpuState.
func (r *routine) after(i int) state {
	d := r.end(i)
	switch c := r.calls[i]; c.kind {
	case callNone:
		return d
	case callDirect:
		return d &^ (c.target.entry | c.target.writes)
	}
	// callTable commits everything too. Its entries differ in what they need.
	return 0
}

// waits reports an edge on which the host may have run an interrupt: the
// waiting one of a poll, and any behind a read that can yield.
func (r *routine) waits(i int, e Edge) bool {
	b := &r.Blocks[i]
	return r.yields(i) || b.Poll != "" && !b.PollsDevice && e == b.Next[1]
}

// handover is what a direct tail has to find in CpuState: whatever it needs,
// and whatever it will not replace, since this body never runs again.
func (t *routine) handover(dirty state) state { return dirty &^ (t.writes &^ t.entry) }

// leaves is what a call the runtime makes has to find in CpuState. Everything,
// unless the callee is known to replace some of it before anyone can look.
func (c *call) leaves(dirty state) state {
	if c.kind == callOpen {
		return c.target.handover(dirty)
	}
	return dirty
}

func (r *routine) solveLive() {
	r.live = r.backward(func(i int) state {
		// Values a body needs at the end of block i for its own commits.
		use := state(0)
		d := r.end(i)
		switch c := r.calls[i]; c.kind {
		case callDirect:
			// Committed for the callee, or kept for a chain that stops.
			return d & (c.target.entry | ^c.target.writes)
		case callOrdinary, callIndexed, callOpen, callTable:
			return c.leaves(d)
		}
		b := &r.Blocks[i]
		switch r.leaves[i] {
		case leaveReturn, leaveFrame, leaveIndirect, leaveTable:
			return d
		case leaveInterrupt:
			return d & sRegs
		}
		if b.Poll != "" || r.yields(i) || b.movesStack() {
			use |= d
		}
		for _, to := range b.Next {
			if to.Target >= 0 && r.mismatched(i, to.Target) {
				use |= d
			}
		}
		if b.pullsP() {
			use |= r.dirty[i] & sRegs
			for _, a := range r.accesses(i) {
				use |= a.def & sRegs
			}
		}
		return use
	}, func(i, e int) state {
		if t := r.tails[i][e]; t.direct {
			return t.target.handover(r.after(i))
		}
		return r.after(i)
	}, func(i int) state { return r.dirty[i] })

	need := r.backward(func(i int) state {
		switch c := r.calls[i]; c.kind {
		case callDirect:
			return c.target.entry
		case callOrdinary, callIndexed, callOpen, callTable:
			return sAll
		}
		b := &r.Blocks[i]
		if r.leaves[i] != leaveNone || b.Poll != "" || r.yields(i) || b.movesStack() {
			return r.writes
		}
		for _, to := range b.Next {
			if to.Target >= 0 && r.mismatched(i, to.Target) {
				return r.writes
			}
		}
		if b.pullsP() {
			return r.writes
		}
		return 0
	}, func(i, e int) state {
		if t := r.tails[i][e]; t.direct {
			return t.target.entry | r.writes&^t.target.writes
		}
		return r.writes
	}, func(int) state { return r.writes })
	r.entry = need[r.Entry]
}

func (b *Block) pullsP() bool {
	if len(b.Code) == 0 {
		return false
	}
	for _, raw := range b.last().Ops {
		if op, ok := raw.(ir.PullReg); ok && op.Reg == ir.P {
			return true
		}
	}
	return false
}

// mismatched edges reach a block whose stack depth was fixed by another path.
func (r *routine) mismatched(from, to int) bool {
	f := r.checked(from)
	r.run(from, &f, nil)
	if r.Blocks[from].Banked {
		f.depth--
	}
	return !r.in[to].sameMode(&f)
}

// backward solves liveness. tail gives the uses behind a block's operations,
// away those behind an edge that leaves this body, and handed the uses
// wherever control returns to the ordinary body.
func (r *routine) backward(tail func(int) state, away func(i, e int) state, handed func(int) state) []state {
	n := len(r.Blocks)
	live := make([]state, n)
	tails, lists := make([]state, n), make([][]access, n)
	for i := range r.Blocks {
		if r.owned(i) {
			tails[i], lists[i] = tail(i), r.accesses(i)
		}
	}
	for changed := true; changed; {
		changed = false
		for i := n - 1; i >= 0; i-- {
			if !r.in[i].seen {
				continue
			}
			v := state(0)
			if r.stop[i] != "" {
				v = handed(i)
			} else {
				for n, e := range r.Blocks[i].Next {
					if e.Target < 0 {
						v |= away(i, n)
					} else if !r.waits(i, e) {
						v |= live[e.Target]
					}
				}
				switch c := r.calls[i]; c.kind {
				case callDirect:
					v &^= c.target.writes
				case callOrdinary, callIndexed, callOpen, callTable:
					v = 0
				}
				v |= tails[i]
				for j := len(lists[i]) - 1; j >= 0; j-- {
					v = v&^lists[i][j].def | lists[i][j].use
				}
				if g := r.guards[i]; r.checks[i] != 0 || g[0].on || g[1].on || r.Blocks[i].Table != nil || r.Blocks[i].Yields || r.host[i] != hostNever || r.in[i].free {
					v |= handed(i)
				}
			}
			if v != live[i] {
				live[i], changed = v, true
			}
		}
	}
	return live
}
