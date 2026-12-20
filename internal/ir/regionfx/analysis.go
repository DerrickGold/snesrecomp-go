package regionfx

import (
	"cmp"
	"math"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/graph"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

type Key struct {
	PC uint32 `json:"pc"`
	M  uint8  `json:"m"`
	X  uint8  `json:"x"`
}

// Cost uses the native-mode instruction model in cpu65816.EstimateClocks.
// Add Base per visit and Taken for a taken conditional edge. Add DirectPage
// if D is unaligned and subtract IORebate if DB selects the IO quadrant at
// each contributing instruction. Aggregates assume those predicates stay
// constant. Uncertain and the adjustment fields are never rounded away.
type Cost struct {
	Base       uint64 `json:"base"`
	DirectPage uint64 `json:"direct_page,omitempty"`
	IORebate   uint64 `json:"io_rebate,omitempty"`
	Taken      uint64 `json:"taken,omitempty"`
	Uncertain  bool   `json:"uncertain,omitempty"`
}

func (c *Cost) add(d Cost) bool {
	// Each adjustment is bounded by its instruction's base. A DAG with two
	// calls per level can overflow even though a single block cannot.
	if math.MaxUint64-c.Base < d.Base {
		return false
	}
	c.Base += d.Base
	c.DirectPage += d.DirectPage
	c.IORebate += d.IORebate
	c.Taken += d.Taken
	c.Uncertain = c.Uncertain || d.Uncertain
	return true
}

// A Term is local to one decoded block. Add the referenced callee separately
// per visit. Block numbers refer to positions in the owning routine's Terms.
type Term struct {
	Key
	Cost
	Call      *Key  `json:"call,omitempty"`
	Next      []int `json:"next,omitempty"`
	TakenEdge *int  `json:"taken_edge,omitempty"`
	// StraightFrom is a candidate predecessor for a single scheduler
	// reservation. Both entry checks are still required without a grant.
	StraightFrom *int `json:"straight_from,omitempty"`
	linear       bool
	local        Effects
	callLong     bool
	stop         bool
}

type Summary struct {
	Effects
	InterruptMemory string `json:"interrupt_memory_if_stack_in_low_wram"`
}

type Loop struct {
	Summary
	Blocks  []int `json:"blocks"`
	Entries []int `json:"entries"`
	// For a simple loop, charge PerLap each lap with its Taken penalty
	// on either the backedge or the exit, according to TakenOnExit.
	PerLap      *Cost `json:"per_lap,omitempty"`
	TakenOnExit bool  `json:"taken_on_exit,omitempty"`
}

type Routine struct {
	Key
	Summary
	Entry   int    `json:"entry"`
	Terms   []Term `json:"terms,omitempty"`
	Fixed   *Cost  `json:"fixed,omitempty"`
	Loops   []Loop `json:"loops,omitempty"`
	returns uint8
}

const (
	retShort = 1 << iota
	retLong
	retInterrupt
)

func Inspect(k Key, f ir.RoutineFlow, decoded [][]*cpu65816.Instruction, hooks []bool) Routine {
	r := Routine{Key: k, Entry: f.Entry}
	if len(f.Blocks) == 0 || len(f.Blocks) != len(decoded) || f.Entry < 0 || f.Entry >= len(f.Blocks) {
		r.unknown("missing-body")
		return r
	}
	for _, b := range f.Blocks {
		for _, edge := range b.Exit.Edges {
			if edge.Target < -1 || edge.Target >= len(f.Blocks) {
				r.unknown("invalid-edge")
				return r
			}
		}
	}
	for n, b := range f.Blocks {
		t := Term{Key: Key{b.PC, b.M, b.X}}
		e := &t.local
		if n < len(hooks) && hooks[n] {
			e.unknown("hook")
			t.stop = true
		}
		if _, ok := ir.ClassifyWait(f, n); ok {
			e.Wait = true
		}
		for _, ins := range b.Instructions {
			if len(ins) == 0 {
				e.unknown("empty-instruction")
				t.stop = true
			}
			for _, op := range ins {
				e.observe(op)
				// The timing model only prices the first move byte. Mode
				// changes can invalidate the remaining decoded widths.
				switch op := op.(type) {
				case ir.BlockMove, ir.ExchangeCarryEmulation:
					t.stop = true
				case ir.PullReg:
					t.stop = t.stop || op.Reg == ir.P
				}
			}
		}
		if len(b.Instructions) != len(decoded[n]) || len(decoded[n]) == 0 {
			e.unknown("missing-instruction")
			t.stop = true
		}
		for _, i := range decoded[n] {
			if i == nil || !i.MatchesWidth(i.M, i.X) {
				e.unknown("invalid-instruction")
				t.stop = true
				continue
			}
			c := cpu65816.EstimateClocks(i, i.M, i.X)
			t.Cost.add(Cost{uint64(c.Base), uint64(c.DirectPage), uint64(c.IORebate), uint64(c.Taken), c.Uncertain})
		}
		exit := b.Exit
		t.linear = exit.Frame == ir.NoFrame && !exit.Opaque && exit.Call == nil && len(exit.Edges) == 1 && (exit.Edges[0].Kind == ir.FlowNext || exit.Edges[0].Kind == ir.FlowJump)
		if exit.Return != nil {
			switch {
			case exit.Return.Interrupt:
				r.returns |= retInterrupt
			case exit.Return.Long:
				r.returns |= retLong
			default:
				r.returns |= retShort
			}
		}
		if exit.Opaque && (exit.Return == nil || !exit.Return.Interrupt) || exit.Indexed != nil || len(exit.Edges) == 0 && exit.Return == nil {
			e.unknown("open-control")
			t.stop = true
		}
		if call := exit.Call; call != nil && call.Target != nil && !call.Indirect {
			t.Call = &Key{*call.Target, call.EntryM, call.EntryX}
			t.callLong = call.Long
		}
		for _, edge := range exit.Edges {
			if edge.Target < 0 || edge.Kind == ir.FlowDispatch {
				e.unknown("external-edge")
				t.stop = true
			}
			if edge.Kind == ir.FlowTaken {
				dst := edge.Target
				t.TakenEdge = &dst
			}
			t.Next = append(t.Next, edge.Target)
		}
		if t.Taken != 0 && t.TakenEdge == nil {
			t.Uncertain = true
			t.stop = true
		}
		r.Terms = append(r.Terms, t)
	}
	for _, c := range ir.FindLoops(f) {
		r.Loops = append(r.Loops, Loop{Blocks: c.Blocks, Entries: c.Entries})
	}
	return r
}

// Fold the callee's own fixed estimate into a straight path. Missing costs,
// branchy callees and overflows leave the per-block formula available.
func (t Term) charge(c *Cost, index map[Key]*Routine) bool {
	if t.stop || !c.add(t.Cost) {
		return false
	}
	if t.Call == nil {
		return true
	}
	target := index[*t.Call]
	return target != nil && target.Fixed != nil && c.add(*target.Fixed)
}

// A per-lap price needs one path, starting at the sole entry, with one
// conditional latch back to that entry. Side exits and nested loops keep
// their own visit and taken terms rather than getting a fabricated price.
func (l *Loop) price(terms []Term, index map[Key]*Routine) {
	if len(l.Entries) != 1 {
		return
	}
	head := l.Entries[0]
	next := head
	var c Cost
	for n := range l.Blocks {
		if _, ok := slices.BinarySearch(l.Blocks, next); !ok {
			return
		}
		t := terms[next]
		if !t.charge(&c, index) {
			return
		}
		if n == len(l.Blocks)-1 {
			if len(t.Next) != 2 || t.TakenEdge == nil || t.Taken == 0 {
				return
			}
			a, b := t.Next[0], t.Next[1]
			if a != head {
				a, b = b, a
			}
			if a != head || slices.Contains(l.Blocks, b) {
				return
			}
			l.PerLap = &c
			l.TakenOnExit = *t.TakenEdge != head
			return
		}
		if len(t.Next) != 1 || t.Taken != 0 {
			return
		}
		next = t.Next[0]
		if next == head {
			return
		}
	}
}

func (r *Routine) price(index map[Key]*Routine) {
	if len(r.Terms) == 0 || len(r.Loops) != 0 {
		return
	}
	var c Cost
	for n, pc := 1, r.Entry; n <= len(r.Terms) && pc >= 0 && pc < len(r.Terms); n++ {
		t := r.Terms[pc]
		if len(t.Next) > 1 || !t.charge(&c, index) {
			return
		}
		if len(t.Next) == 0 {
			if n == len(r.Terms) && r.returns != 0 {
				r.Fixed = &c
			}
			return
		}
		pc = t.Next[0]
	}
}

type Report struct {
	Version          int       `json:"version"`
	Source           string    `json:"semantic_source_sha256"`
	InterruptEntries []Key     `json:"interrupt_entries"`
	Interrupts       Effects   `json:"interrupts"`
	Routines         []Routine `json:"routines"`
}

// Analyze takes ownership of routines. Components are visited callees first.
// Recursive calls have no fixed price. Every member sees all effects of
// its component, including direct calls leaving the component.
func Analyze(routines []Routine, vectors []Key) Report {
	report := Report{Version: 1, Routines: routines, InterruptEntries: vectors}
	slices.SortFunc(routines, func(a, b Routine) int {
		if a.PC != b.PC {
			return cmp.Compare(a.PC, b.PC)
		}
		if a.M != b.M {
			return cmp.Compare(a.M, b.M)
		}
		return cmp.Compare(a.X, b.X)
	})
	index := make(map[Key]*Routine, len(routines))
	ids := make(map[Key]int, len(routines))
	for n := range routines {
		r := &routines[n]
		if prev, ok := index[r.Key]; ok {
			prev.unknown("ambiguous-variant")
			r.unknown("ambiguous-variant")
		}
		index[r.Key] = r
		ids[r.Key] = n
	}
	markStraightEdges(routines)
	next := make([][]int, len(routines))
	for i, r := range routines {
		for j := range r.Terms {
			t := &r.Terms[j]
			if t.Call == nil {
				continue
			}
			target := index[*t.Call]
			if target == nil {
				t.local.unknown("missing-callee")
				t.stop = true
				continue
			}
			want := uint8(retShort)
			if t.callLong {
				want = retLong
			}
			if target.returns != want {
				t.local.unknown("callee-return")
				t.stop = true
			}
			next[i] = append(next[i], ids[*t.Call])
		}
	}
	for _, component := range graph.Components(next) {
		var all Effects
		recursive := len(component) > 1 || slices.Contains(next[component[0]], component[0])
		if recursive {
			all.unknown("recursive-call")
		}
		for _, n := range component {
			r := &routines[n]
			all.add(r.Effects)
			for _, t := range r.Terms {
				all.add(t.local)
			}
			for _, dst := range next[n] {
				all.add(routines[dst].Effects)
			}
			if !recursive {
				r.price(index)
			}
		}
		all.normalize()
		for _, n := range component {
			routines[n].Effects = all
		}
	}
	irq := &report.Interrupts
	irq.StackWrite = true // automatic frame on interrupt entry
	if len(vectors) != 8 {
		irq.unknown("missing-vector")
	}
	for _, v := range vectors {
		r := index[v]
		if r == nil {
			irq.unknown("missing-interrupt-variant")
			continue
		}
		if r.returns != retInterrupt {
			irq.unknown("interrupt-return")
		}
		irq.add(r.Effects)
	}
	irq.normalize()
	for i := range routines {
		r := &routines[i]
		r.InterruptMemory = MemoryOverlap(r.Effects, *irq)
		for j := range r.Loops {
			l := &r.Loops[j]
			for _, block := range l.Blocks {
				t := r.Terms[block]
				l.add(t.local)
				if t.Call != nil && index[*t.Call] != nil {
					l.add(index[*t.Call].Effects)
				}
			}
			l.normalize()
			l.InterruptMemory = MemoryOverlap(l.Effects, *irq)
			l.price(r.Terms, index)
		}
	}
	return report
}

// markStraightEdges deliberately excludes cycle members and alternate
// owners. This is a scheduling candidate census, never proof of an
// interrupt-free interval or permission to omit a history record.
func markStraightEdges(rs []Routine) {
	owners := map[Key]int{}
	for _, r := range rs {
		for _, t := range r.Terms {
			owners[t.Key]++
		}
	}
	for _, r := range rs {
		pinned := make([]bool, len(r.Terms))
		incoming := make([]int, len(r.Terms))
		for _, l := range r.Loops {
			for _, i := range l.Blocks {
				pinned[i] = true
			}
		}
		for i, t := range r.Terms {
			e := t.local
			if t.stop || t.Uncertain || t.Call != nil || e.Device || e.Wait || e.ChangesI || e.StackRead || e.StackWrite || len(e.Unknown) > 0 || owners[t.Key] != 1 {
				pinned[i] = true
			}
			for _, d := range t.Next {
				if d >= 0 && d < len(incoming) {
					incoming[d]++
				}
			}
		}
		for i, t := range r.Terms {
			if !t.linear || pinned[i] || len(t.Next) != 1 {
				continue
			}
			d := t.Next[0]
			if d < 0 || d >= len(r.Terms) || d == r.Entry || d == i || pinned[d] || incoming[d] != 1 {
				continue
			}
			dst := &r.Terms[d]
			if t.M == dst.M && t.X == dst.X {
				dst.StraightFrom = new(i)
			}
		}
	}
}
