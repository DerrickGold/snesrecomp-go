package regions

import (
	"fmt"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

// MemoryPlan describes a complete local cycle. Its windows bound all
// iterations before the first observable operation. In particular there
// is no speculative prefix to replay after a mapper read or WRAM store.
type MemoryPlan struct {
	Countdown     *Countdown `json:",omitempty"`
	LocalState    bool       `json:",omitempty"`
	Reads, Stores int
	Counter       *MemoryCounter  `json:",omitempty"`
	Descending    ir.Reg          `json:",omitempty"`
	Pointers      []PointerWindow `json:",omitempty"`
}

type PointerWindow struct {
	Slot  uint32
	Long  bool
	Write bool
	// End is relative to the loaded pointer, plus an optional entry index.
	Index ir.Reg
	End   uint32
}

func (g *Graph) addMemoryLoops() {
	claimed := make([]bool, len(g.Nodes))
	for _, p := range g.State {
		for _, b := range p.Blocks {
			if b.Depth == 0 {
				claimed[b.Node] = true
			}
		}
	}
	// A complete lookup function already owns its inner loops.
	lookups := map[int]bool{}
	for _, p := range g.LoweredLookups {
		lookups[p.Owner] = true
	}
	var order []*Loop
	for i := range g.Loops {
		l := &g.Loops[i]
		if len(l.Calls) != 0 || len(l.Guards) != 0 {
			continue // separate call planner
		}
		switch {
		case len(l.Entries) != 1:
			l.Check.MemoryMiss = "entry-count"
		case len(l.Exits) == 0:
			l.Check.MemoryMiss = "no-exit"
		case len(l.Members) > maxStateBlocks:
			l.Check.MemoryMiss = "block-budget"
		default:
			order = append(order, l)
		}
	}
	// Prefer an enclosing cycle when all its paths pass. A rejected
	// enclosing loop leaves each inner loop available for consideration.
	slices.SortStableFunc(order, func(a, b *Loop) int { return len(b.Members) - len(a.Members) })
	for _, l := range order {
		h := l.Entries[0]
		if claimed[h] || lookups[g.Nodes[h].Owner] {
			l.Check.MemoryMiss = "covered-header"
			continue
		}
		p, miss := g.memoryLoop(l, claimed)
		l.Check.MemoryMiss = miss
		if p != nil {
			for _, b := range p.Blocks {
				claimed[b.Node] = true
			}
			g.State = append(g.State, p)
			l.Check.Result = "memory"
		}
	}
}

func (g *Graph) memoryLoop(l *Loop, claimed []bool) (*StatePlan, string) {
	head := l.Entries[0]
	root := &g.Nodes[head]
	p := &StatePlan{Owner: root.Owner, Header: head, Root: root.Start, PStack: root.PStack, PDepth: root.PDepth, Kind: "loop",
		Memory: &MemoryPlan{}, Traversal: &TraversalPlan{}, Recovery: &RecoveryPlan{}}
	for _, e := range l.Exits {
		if e.Reason != "branch" {
			return nil, "exit-kind"
		}
	}
	ids := map[int]int{head: 0}
	for _, id := range l.Members {
		if id != head {
			ids[id] = len(ids)
		}
	}
	p.Blocks = make([]StateNode, len(ids))
	seg := segment{g: g, plan: p}
	size := 0
	for _, id := range l.Members {
		n := &g.Nodes[id]
		if claimed[id] {
			return nil, "covered-block"
		}
		if n.Owner != p.Owner || !sameStatus(root, n, true) || n.Start.M != root.Start.M || n.Start.X != root.Start.X {
			return nil, "body-context"
		}
		b, _, ok := n.localStateStep(id, true, g.Policy.Stack && g.Policy.allow(p.Root))
		if !ok {
			l.Check.MemoryBlock = n.Start.Address
			if len(b.effects) < len(b.Body) {
				for _, op := range b.Body[len(b.effects)] {
					l.Check.MemoryOps = append(l.Check.MemoryOps, fmt.Sprintf("%T", op))
				}
				return nil, "instruction"
			}
			return nil, "control-or-status"
		}
		size += len(b.Body)
		if size > maxStateInstructions {
			return nil, "instruction-budget"
		}
		for _, e := range b.effects {
			p.Memory.LocalState = p.Memory.LocalState || e.Stack.Width != 0 || e.NextM != e.M
			p.Binary = p.Binary || e.Decimal
			p.CheckDB = p.CheckDB || e.CheckDB
		}
		for k, to := range n.Next {
			dst, inside := ids[to]
			if !inside {
				v := &g.Nodes[to]
				if v.Owner != p.Owner || !sameStatus(root, v, true) || v.Start.M != root.Start.M || v.Start.X != root.Start.X || v.Start.Address>>16 != root.Start.Address>>16 {
					return nil, "exit-context"
				}
				dst = seg.exit(to)
			}
			if k == 0 {
				b.Next = dst
			} else {
				b.Taken = dst
			}
		}
		p.Blocks[ids[id]] = b
	}
	if len(p.Exits) == 0 {
		return nil, "no-local-exit"
	}
	p.Exit, p.End = p.Exits[0].Node, p.Exits[0].Key
	// Keep the original latch for proving progress. Dead-state removal
	// may remove its final flag writes or change operation numbering.
	if p.Memory.LocalState && !p.stackBalance() {
		return nil, "stack-balance"
	}
	facts := p.indexInputs()
	bounds := p.memoryBounds(facts, l.Check, g.Policy.Countdown && g.Policy.allow(p.Root))
	p.exitState(g)
	if !p.solveStateRounds(g.Policy.Rounds) {
		return nil, "no-net-writes"
	}
	if miss := p.memoryWindows(bounds, facts, l.Check); miss != "" {
		return nil, miss
	}
	return p, ""
}

// Each bound is either a constant maximum or the live entry index plus
// a displacement. Unsigned positive increments that wrap only reduce
// that upper bound. Do not treat a decrement that way without proving
// termination at zero or a sign change.
type memoryBound struct {
	entry ir.Reg
	extra uint32
}

// CursorCheck explains why the latch proof supplied no bound for
// a changing second index. Advance sums over all arms and can overestimate
// an individual lap. An unrecognized update has no reported advance.
type CursorCheck struct {
	Index   ir.Reg
	Advance int `json:",omitempty"`
	Reason  string
}

func (p *StatePlan) memoryBounds(facts []indexFacts, check *LoopCheck, dynamic bool) map[ir.Reg]memoryBound {
	bounds := map[ir.Reg]memoryBound{}
	var changes ir.ContinuationState
	latch := -1
	for i, b := range p.Blocks {
		for _, e := range b.effects {
			changes |= e.Defs
		}
		if b.Next == 0 || b.Taken == 0 {
			if latch != -1 || b.Next == 0 {
				latch = -2
			} else {
				latch = i
			}
		}
	}
	for _, r := range []ir.Reg{ir.X, ir.Y} {
		if addressBase(ir.SegRef{Index: &r}).invariant(changes) {
			bounds[r] = memoryBound{entry: r}
		}
	}
	if latch < 0 {
		return bounds
	}
	b := p.Blocks[latch]
	if b.Branch == nil || b.Branch.TakeIf != 0 || len(b.Body) == 0 {
		return bounds
	}
	end := len(b.Body) - 1
	limit := value.Mask(ir.IndexWidth(p.Root.X))
	if count, ok := single[ir.IncMem](b.Body[end]); ok && b.Branch.Flag == ir.ZF && count.Seg.Kind == ir.Direct && count.Seg.Index == nil && len(p.Blocks) == 1 && p.Root.X == 0 {
		if c := p.directCounter(count); c != nil && p.StackBytes == 0 {
			p.Memory.Counter = c
			bounds[ir.X] = memoryBound{entry: ir.X}
			bounds[ir.Y] = memoryBound{entry: ir.Y}
		}
		return bounds
	}
	testFact, compare := immediateOp(b.Body[end], ir.Compare)
	cmp, r := testFact.Literal.Value, testFact.Reg.Reg
	if compare {
		op := testFact.ALU
		if cmp == 0 || cmp > limit || op.Width != ir.IndexWidth(p.Root.X) || op.Omit != 0 {
			return bounds
		}
		end--
	} else {
		op, ok := single[ir.IncReg](b.Body[end])
		if !ok {
			return bounds
		}
		r = op.Reg
	}
	if r != ir.X && r != ir.Y || !addressBase(ir.SegRef{Index: &r}).invariant(facts[latch].changed) {
		return bounds
	}
	step, prefix := latchStep(b.Body[:end+1], r, compare)
	if step == 0 || step > int(limit) || step < -int(limit) || writesIndex(b.Body[:prefix], r) {
		return bounds
	}
	ind, _ := proveInduction(r, p.Root.X, step, compare, cmp, b.Branch.Flag)
	if ind == nil {
		return bounds
	}
	var trips uint32
	if compare {
		bounds[r] = memoryBound{extra: ind.Max}
		trips = (ind.Max-ind.Min)/uint32(step) + 1
	} else {
		bounds[r] = memoryBound{entry: r}
	}
	p.Traversal.Index = ind
	// A second cursor can advance at a different rate on each arm.
	// Sum over all arms only when the latch cuts every cycle.
	other := ir.X
	if r == ir.X {
		other = ir.Y
	}
	if d, ok := p.cursorAdvance(other); ok {
		switch {
		case d > 0 && trips > 0 && uint32(d) <= limit/trips:
			bounds[other] = memoryBound{entry: other, extra: uint32(d) * (trips - 1)}
		case d < 0 && step < 0 && d >= step:
			// At most (counter-Min)/(-step) backedges. If the second
			// index falls no faster, this one guard excludes underflow
			// at every subsequent header. The final decrement may wrap.
			bounds[other] = memoryBound{entry: other}
			p.Memory.Descending = other
		case d > 0 && trips == 0:
			check.Secondary = &CursorCheck{other, d, "dynamic-trip-count"}
			// Retain the scalar loop and its final flag-setting update. This
			// is a bound on the last access, not a new iteration count.
			if dynamic && p.Root.X == 0 && d <= 65535 && step < 0 && p.StackBytes == 0 {
				p.Memory.Countdown = &Countdown{Counter: r, Cursor: other, Advance: uint32(d), Decrement: uint32(-step), Min: ind.Min}
				bounds[other] = memoryBound{entry: other}
			}
		case d > 0:
			check.Secondary = &CursorCheck{other, d, "advance-overflow"}
		case d < 0:
			check.Secondary = &CursorCheck{other, d, "underflow-risk"}
		}
	} else {
		check.Secondary = &CursorCheck{Index: other, Reason: "unknown-advance"}
	}
	return bounds
}

func (p *StatePlan) cursorAdvance(r ir.Reg) (int, bool) {
	seen := make([]uint8, len(p.Blocks))
	var total int
	var visit func(int) bool
	visit = func(i int) bool {
		if seen[i] != 0 {
			return seen[i] == 2
		}
		seen[i] = 1
		b := p.Blocks[i]
		for j, ops := range b.Body {
			for _, raw := range ops {
				if addressBase(ir.SegRef{Index: &r}).invariant(ir.RegionIndexWrites(raw)) {
					continue
				}
				// Reuse the affine proof for equal-width, binary arithmetic
				// through A. The original flag and register writes still run.
				var delta int
				if op, ok := raw.(ir.IncReg); ok {
					delta = op.Delta
				} else {
					delta = p.indexStep(b, j, raw)
				}
				if delta == 0 || delta < -65535 || delta > 65535 || total < 0 && delta > 0 || total > 0 && delta < 0 {
					return false
				}
				total += delta
			}
		}
		for _, dst := range []int{b.Next, b.Taken} {
			if dst > 0 && !visit(dst) {
				return false
			}
		}
		seen[i] = 2
		return true
	}
	ok := visit(0)
	return total, ok
}

// RejectedAccess identifies the first operand that failed preflight.
// Extra is the conservative maximum displacement above Entry (or zero).
// A full-width bound says nothing about the values observed at runtime.
type RejectedAccess struct {
	Kind         ir.SegKind
	Offset       uint32
	Index, Entry ir.Reg
	Extra        uint32
	Width        int
	Changed      bool
	Write        bool
}

// Compute windows from the final operation stream, after liveness. Earlier
// index changes can only invalidate facts. They cannot justify reading an
// old value on the other side of a join.
func (p *StatePlan) memoryWindows(bounds map[ir.Reg]memoryBound, facts []indexFacts, check *LoopCheck) string {
	a := &AddressPlan{IndependentPB: p.independentPB(), NoRetry: true, ops: map[addressSite]Access{}}
	t := p.Traversal
	indexed := false
	usedDescending, usedCountdown := false, false
	var pointerReads []addressSite
	for i, b := range p.Blocks {
		changed := facts[i].changed
		for j, ins := range b.Body {
			for k, raw := range ins {
				s, width, read, write := ir.MemoryOperand(raw)
				if !read && !write {
					changed |= ir.RegionIndexWrites(raw)
					continue
				}
				if write {
					p.Memory.Stores++
				} else {
					p.Memory.Reads++
				}
				var v memoryBound
				if s.Index != nil {
					indexed = true
					r := *s.Index
					x, ok := bounds[r]
					switch {
					case ok && addressBase(s).invariant(changed):
						v = x
						usedDescending = usedDescending || r == p.Memory.Descending
						usedCountdown = usedCountdown || (p.Memory.Countdown != nil && p.Memory.Countdown.Cursor == r)
					case p.Memory.Countdown != nil && p.Memory.Countdown.Cursor == r:
						return "changed-cursor"
					case p.Root.X != 0:
						v.extra = 255
					default:
						v.extra = 65535
						if lim, ok := indexLimit(b, j, r); ok && k == 0 {
							v.extra = lim
						}
					}
				}
				reject := func(reason string) string {
					check.MemoryBlock = b.PC
					op := &RejectedAccess{Kind: s.Kind, Offset: s.Offset, Entry: v.entry, Extra: v.extra, Width: width, Write: write}
					if s.Index != nil {
						op.Index = *s.Index
						op.Changed = !addressBase(s).invariant(changed)
					}
					check.MemoryAccess = op
					return reason
				}
				site := addressSite{i, j, k}
				a.Checks++
				if s.Kind == ir.DPIndirect || s.Kind == ir.DPIndirectLong {
					indexed = true
					w := PointerWindow{Slot: s.Offset, Long: s.Kind == ir.DPIndirectLong, Index: v.entry, End: v.extra + uint32(width), Write: write}
					if w.End > 0x10000 {
						return reject("pointer-range")
					}
					if !p.Memory.addPointer(w) {
						return reject("pointer-window")
					}
					a.ops[site] = Access{Covered: true, Preloaded: true}
					if !write {
						pointerReads = append(pointerReads, site)
					}
					continue
				}
				w := TraversalWindow{Kind: s.Kind, Index: v.entry, First: s.Offset, End: s.Offset + uint32(width) + v.extra, Write: write}
				switch s.Kind {
				case ir.Long:
					if ram, ok := ir.FullWorkRAMBank(*s.Bank); ok {
						w.Kind = ir.WorkRAM
						w.First += ram.Base
						w.End += ram.Base
					} else {
						if write || !highTable(s) {
							return reject("long-address")
						}
						w.High = true
					}
				case ir.AbsoluteBank:
					// Do not clone register programming loops. Only the WRAM
					// banks can take the direct high store path.
					if s.Offset >= 0x2000 && s.Offset < 0x8000 {
						return reject("banked-io-range")
					}
					w.High = !write && highTable(s)
				case ir.Direct, ir.WorkRAM:
				default:
					return reject("address-mode")
				}
				if w.Kind == ir.WorkRAM {
					if w.End > 0x20000 {
						return reject("wram-range")
					}
				} else if w.Kind == ir.Direct && w.End > 0x2000 {
					return reject("direct-range")
				} else if w.End > 0x10000 {
					return reject("bank-range")
				}
				if w.High {
					t.TableReads++
				}
				a.ops[site] = Access{Covered: true, BusRead: w.High}
				mergeWindow(&t.Entry, w)
			}
		}
	}
	if !usedCountdown {
		p.Memory.Countdown = nil
	}
	if !usedDescending {
		p.Memory.Descending = ""
	}
	for _, v := range p.Memory.Pointers {
		size := uint32(2)
		if v.Long {
			size++
		}
		for _, w := range t.Entry {
			// This alias test would unconditionally reject at runtime.
			if w.Write && w.Kind == ir.Direct && w.Index == "" && !ir.DisjointBytes(w.First, int(w.End-w.First), v.Slot, int(size)) {
				return "pointer-alias"
			}
		}
		if v.Write {
			continue
		}
		for _, site := range pointerReads {
			s := p.Blocks[site.block].Body[site.ins][site.op].(ir.Read).Seg
			if s.Offset == v.Slot && (s.Kind == ir.DPIndirectLong) == v.Long {
				access := a.ops[site]
				access.BusRead = true
				a.ops[site] = access
			}
		}
	}
	if p.StackBytes != 0 && (len(p.Memory.Pointers) != 0 || p.Memory.Counter != nil) {
		return "stack-pointer-alias"
	}
	if !indexed {
		return "no-index"
	}
	if p.Memory.Stores == 0 {
		return "no-store"
	}
	p.Addresses = a
	return ""
}

func (m *MemoryPlan) addPointer(w PointerWindow) bool {
	for i := range m.Pointers {
		v := &m.Pointers[i]
		if v.Slot == w.Slot && v.Long == w.Long {
			if v.Index != w.Index {
				return false
			}
			v.Write = v.Write || w.Write
			v.End = max(v.End, w.End)
			return true
		}
	}
	m.Pointers = append(m.Pointers, w)
	return true
}

// MemoryCounter is the last instruction before BNE. Each visit changes
// one direct-page counter, including the initial zero (a full wrap).
type MemoryCounter struct {
	Offset       uint32
	Width, Delta int
	StepX, StepY uint32
}

// A memory bound is valid only if no other store can change its value.
// Limit this proof to a single latch with monotonically advancing cursors.
// Every cursor use must precede its increments. The preflight verifies
// disjoint physical addresses and the final in-range access of each array.
func (p *StatePlan) directCounter(count ir.IncMem) *MemoryCounter {
	b := p.Blocks[0]
	c := &MemoryCounter{Offset: count.Seg.Offset, Width: count.Width, Delta: count.Delta}
	var changed ir.ContinuationState
	stores := 0
	for _, ops := range b.Body[:len(b.Body)-1] {
		for _, op := range ops {
			s, _, read, write := plannedAccess(op)
			switch {
			case write:
				if read || s.Kind != ir.AbsoluteBank || s.Index == nil {
					return nil
				}
				stores++
			case !read:
				changes := ir.RegionIndexWrites(op)
				if changes == 0 {
					continue
				}
				step, ok := op.(ir.IncReg)
				if !ok || step.Delta < 0 || step.Delta > 65535 {
					return nil
				}
				if step.Reg == ir.X {
					c.StepX += uint32(step.Delta)
				} else {
					c.StepY += uint32(step.Delta)
				}
				changed |= changes
				continue
			}
			if !addressBase(s).invariant(changed) {
				return nil
			}
		}
	}
	if stores == 0 || c.StepX > 65535 || c.StepY > 65535 || c.StepX+c.StepY == 0 {
		return nil
	}
	return c
}
