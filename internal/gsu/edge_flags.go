package gsu

// A published value may come from a byte extraction (sign in bit 7), a
// MOVES (word sign, overflow in bit 7), or a full arithmetic operation.
type flagSource byte

const (
	wordFlags flagSource = iota
	byteFlags
	moveFlags
	sumFlags
)

func (o nativeOp) flagSource() flagSource {
	switch {
	case o.op == 0x9e || o.op == 0xc0:
		return byteFlags
	case o.op >= 0xb0 && o.op < 0xc0 && o.with:
		return moveFlags
	case o.op >= 0x50 && o.op < 0x70:
		return sumFlags
	}
	return wordFlags
}

// Return the credit needed to reach a kill on every path before any use.
// Count whole regions, not just the operations through the kill. The direct
// edges require that credit even if the overwritten flags occur earlier.
// Bound the search on cycles and branch diamonds. An inconclusive proof
// leaves the ordinary publication and direct links intact.
func (r *region) killBudget(regions map[uint32]*region, bits flagSet, depth int) int {
	if r == nil || r.division != nil || depth == 0 {
		return 0
	}
	for _, o := range r.ops {
		uses, defs := o.flags()
		if o.hook || o.ramBarrier() || uses&bits != 0 {
			return 0
		}
		// A dead definition may not be emitted at all. Keep walking
		// until the live producer, respecting intervening observers.
		bits &^= defs & o.live
		if bits == 0 {
			return r.count
		}
	}
	// Links to a dynamic target (including LOOP's R13), an indirect
	// transfer, or a prefix join may fail even with sufficient credit.
	if len(r.edges) == 0 || r.exit != (operands{}) || len(r.joins) != 0 || len(r.evenChecks) != 0 {
		return 0
	}
	if r.delayed {
		branch := r.ops[len(r.ops)-2]
		if branch.op < 5 || branch.op >= 16 {
			return 0
		}
		target := advance(branch.pc, 2+int(int8(branch.literal)))
		if branch.op != 5 && target != r.end && len(r.edges) != 2 {
			return 0
		}
	}
	worst := 0
	for _, e := range r.edges {
		if e.bulk {
			return 0
		}
		n := regions[e.target].killBudget(regions, bits, depth-1)
		if n == 0 {
			return 0
		}
		worst = max(worst, n)
	}
	return r.count + worst
}

// A sign/zero test reads the result before the delay slot. If the slot
// replaces S/Z, the tested value never needs to make a round trip through
// SFR. C and V retain their own liveness, including a carry read by the slot.
// This value is independent of any flags deferred at the outgoing edge.
func (r *region) planSlotTest() {
	if !r.delayed {
		return
	}
	last := len(r.ops) - 1
	test, slot := &r.ops[last-1], r.ops[last]
	_, slotDefs := slot.flags()
	if test.op < 8 || test.op > 11 || slotDefs&flagSZ == 0 || slot.ramBarrier() {
		return
	}
	r.planBranchValue()
}

// The caller proved that the tested S/Z is dead immediately after the
// test. Keep the result in a local even if the kill is in another block.
func (r *region) planBranchValue() {
	last := len(r.ops) - 1
	test := &r.ops[last-1]
	for j := last - 2; j >= r.joinAt; j-- {
		o := &r.ops[j]
		if o.ramBarrier() || o.hook {
			return
		}
		uses, defs := o.flags()
		if uses&flagSZ != 0 {
			return
		}
		if defs&flagSZ != 0 {
			// Shift and multiply helpers may set SZ and carry together.
			if defs == flagSZ || o.flagSource() == sumFlags || o.flagSource() == moveFlags {
				o.beforeSlot = true
				test.localTest = true
				test.condition = resultTest(test.op, o.flagSource(), "branch_value")
			}
			return
		}
	}
}

// Only one deferred exit value is live. An operand-selector join can bypass
// earlier operations, so a saved result must be defined after that join.
// Save operands by value. The slot may overwrite either register.
func (r *region) planExitFlags(regions map[uint32]*region, report *Report) {
	if r.division != nil || len(r.joins) != 0 {
		return
	}
	r.planSlotTest()
	if len(r.edges) == 0 {
		return
	}
	var test *nativeOp
	for j := len(r.ops) - 1; j >= r.joinAt; j-- {
		o := &r.ops[j]
		if o.ramBarrier() || o.hook {
			return
		}
		uses, defs := o.flags()
		if defs == 0 {
			if uses != 0 {
				if o.op < 6 || o.op > 15 {
					return
				}
				test = o
			}
			continue
		}
		source := o.flagSource()
		if o.live != defs || (defs != flagSZ && source != sumFlags && source != moveFlags) {
			return
		}
		for k := range r.edges {
			e := &r.edges[k]
			if n := regions[e.target].killBudget(regions, defs, 4); n != 0 {
				e.skipFlags = true
				e.killCredit = n
				report.DeferredFlagEdges++
				o.deferFlags = true
				r.late = defs
				r.lateSource = source
			}
		}
		if o.deferFlags && test != nil {
			reads, _ := test.flags()
			if reads&defs != 0 {
				test.localTest = true
				test.condition = resultTest(test.op, source, "pending_value")
			}
		}
		return
	}
}

// Carry comes from the unsigned sum, including complemented subtraction.
// The sign and overflow inputs to a signed branch can have different
// producers. A plain word or byte result leaves the incoming V untouched.
func resultTest(op byte, source flagSource, value string) string {
	sign, overflow := value+" & 0x8000", "g->sfr & SR_GSU_V"
	switch source {
	case byteFlags:
		sign = value + " & 128"
	case moveFlags:
		overflow = value + " & 128"
	case sumFlags:
		overflow = "(pending_x ^ pending_value) & (pending_y ^ pending_value) & 0x8000"
	}
	return [...]string{"!!(" + sign + ") == !!(" + overflow + ")", "!!(" + sign + ") != !!(" + overflow + ")",
		value + " != 0", value + " == 0", "!(" + sign + ")", sign,
		"pending_sum < 0x10000u", "pending_sum >= 0x10000u", "!(" + overflow + ")", overflow}[op-6]
}
