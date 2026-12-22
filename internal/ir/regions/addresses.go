package regions

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// AddressPlan describes one specialized graph, after liveness. A window is
// relative to one base, with an exclusive end. The bank is invariant because
// RegionInstruction admits no changes to D, DB or PB. Long calls still need
// the original PB for their stack image.
type AddressPlan struct {
	IndependentPB, NoRetry, WideUndo bool
	Checks, Remaining                int
	Entry                            []AddressWindow
	Iteration                        []AddressWindow `json:",omitempty"`
	Affine                           bool            `json:",omitempty"`
	ops                              map[addressSite]Access
}

type AddressWindow struct {
	Direct      bool
	Index       ir.Reg
	First, End  uint32
	ReadOnlyROM bool
	Bias        uint32 `json:",omitempty"`
	Upper       uint32 `json:",omitempty"`
	Bounded     bool   `json:",omitempty"`
}

// Covered applies to the final access. Pointer only covers the two bytes
// that hold the indirect address, never the memory reached through it.
type Access struct {
	Covered, Pointer, BusRead, Preloaded, Hardware, LocalProduct bool
}

type addressSite struct{ block, ins, op int }

func (a *AddressPlan) Access(block, ins, op int) Access {
	if a == nil {
		return Access{}
	}
	return a.ops[addressSite{block, ins, op}]
}

type base int

const (
	plainD base = iota
	directX
	directY
	bankX
	bankY
	bases
)

func addressBase(s ir.SegRef) base {
	if s.Index == nil {
		return plainD
	}
	if s.Kind == ir.Direct {
		if *s.Index == ir.X {
			return directX
		}
		return directY
	}
	if *s.Index == ir.X {
		return bankX
	}
	return bankY
}

func (b base) index() ir.Reg {
	switch b {
	case directX, bankX:
		return ir.X
	case directY, bankY:
		return ir.Y
	default:
		return ""
	}
}

func (b base) invariant(changes ir.ContinuationState) bool {
	switch b.index() {
	case ir.X:
		return changes&ir.ChangedX == 0
	case ir.Y:
		return changes&ir.ChangedY == 0
	default:
		return true
	}
}

// An event either defines an index, tests an interval, or accesses memory
// already in range. Pointer values are deliberately never value-numbered.
type addressEvent struct {
	site                  addressSite
	delta                 int
	kill                  ir.ContinuationState
	base                  base
	first, end            uint32
	pointer, store, fixed bool
}

// plannedAccess is the data operand of an instruction the address plans
// admit. TSB and TRB are legal only in an algorithm, which proves its own
// windows, so they are explicitly no access here.
func plannedAccess(op ir.Op) (s ir.SegRef, width int, read, write bool) {
	switch op.(type) {
	case ir.BitSetMem, ir.BitClearMem:
		return
	}
	return ir.MemoryOperand(op)
}

// Local labels keep the actual incoming PB, even when a mapper mirror
// supplied a different bank than the decoder used. A long call still has
// to materialize that bank in its guest return image.
func (p *StatePlan) independentPB() bool {
	bank := p.Root.Address >> 16
	if p.End.Address>>16 != bank {
		return false
	}
	for _, exit := range p.Exits {
		if exit.Key.Address>>16 != bank {
			return false
		}
	}
	for _, n := range p.Blocks {
		if n.CallBytes == 3 || n.PC>>16 != bank || n.Last>>16 != bank {
			return false
		}
	}
	return true
}

func (p *StatePlan) addressEvents(a *AddressPlan) [][]addressEvent {
	events := make([][]addressEvent, len(p.Blocks))
	a.IndependentPB = p.independentPB()
	a.NoRetry = p.StackBytes == 0
	for i, n := range p.Blocks {
		if n.Next == Retry || n.Branch != nil && n.Taken == Retry {
			a.NoRetry = false
		}
		for j, ins := range n.Body {
			for k, op := range ins {
				e := addressEvent{site: addressSite{i, j, k}}
				s, width, read, write := plannedAccess(op)
				if e.store = write; !read && !write {
					if e.kill = ir.RegionIndexWrites(op); e.kill != 0 {
						if p.Recovery != nil {
							e.delta = p.indexStep(n, j, op)
						}
						events[i] = append(events[i], e)
					}
					continue
				}
				a.Checks++
				e.first, e.end = s.Offset, s.Offset+uint32(width)
				switch s.Kind {
				case ir.DPIndirect:
					a.Checks++
					e.pointer, e.end = true, s.Offset+2
					a.NoRetry = false
					a.WideUndo = a.WideUndo || e.store
				case ir.Direct, ir.AbsoluteBank:
					if s.Kind == ir.AbsoluteBank {
						a.WideUndo = a.WideUndo || e.store
						e.fixed = s.Index == nil && e.end <= 0x2000
						if s.Index == nil && !e.fixed {
							a.NoRetry = false
							continue
						}
					}
					e.base = addressBase(s)
					if !e.base.invariant(p.Outputs) {
						a.NoRetry = false
					}
				default:
					// Long and explicit WRAM already have their own bounds.
					// Preserve their bank-end and rollback restrictions.
					a.NoRetry = false
					continue
				}
				events[i] = append(events[i], e)
			}
		}
	}
	a.WideUndo = a.WideUndo && !a.NoRetry
	return events
}

// Guard all arms of a closed, invariant graph before writing anything.
// Only a read-only indexed stream with no subsequent retry can be serviced
// by the normal ROM mapper. A page fetch must never be replayed. On partial
// graphs hoist only mandatory, invariant header checks.
func (p *StatePlan) windows(a *AddressPlan, events [][]addressEvent) (bounds, [bases]bool) {
	var spans [bases]AddressWindow
	var write, rom [bases]bool
	var entry bounds
	for i, block := range events {
		if !a.NoRetry && i != 0 {
			break
		}
		for _, e := range block {
			b := e.base
			if e.fixed || e.kill != 0 || !b.invariant(p.Outputs) {
				continue
			}
			w := &spans[b]
			if w.End == 0 || e.first < w.First {
				w.First = e.first
			}
			w.End = max(w.End, e.end)
			write[b] = write[b] || e.store && !e.pointer
		}
	}
	for b, w := range spans {
		if w.End == 0 {
			continue
		}
		id := base(b)
		w.Direct, w.Index = id < bankX, id.index()
		w.ReadOnlyROM = !w.Direct && !write[b] && a.NoRetry && p.Root.X == 0
		entry[b], rom[b] = w.End, w.ReadOnlyROM
		a.Entry = append(a.Entry, w)
	}
	return entry, rom
}

// The greatest checked exclusive end is a must fact. Across a join only
// the smallest incoming end survives. A definition kills both address
// forms of that index. The header starts fresh on each iteration.
type bounds [bases]uint32

func (v bounds) transfer(block []addressEvent, a *AddressPlan, rom [bases]bool) bounds {
	for _, e := range block {
		if e.kill != 0 {
			// A wrapped increment only makes the effective index smaller.
			// A decrement can wrap upwards, so needs a lower bound.
			if e.delta == 1 {
				for b := directX; b < bases; b++ {
					if !b.invariant(e.kill) && v[b] != 0 {
						v[b]--
					}
				}
				continue
			}
			if e.kill&ir.ChangedX != 0 {
				v[directX], v[bankX] = 0, 0
			}
			if e.kill&ir.ChangedY != 0 {
				v[directY], v[bankY] = 0, 0
			}
			continue
		}
		ok := e.fixed || e.end <= v[e.base]
		if a != nil && ok {
			a.ops[e.site] = Access{Covered: !e.pointer, Pointer: e.pointer, BusRead: !e.fixed && rom[e.base]}
			a.Remaining--
		}
		if !e.fixed {
			v[e.base] = max(v[e.base], e.end)
		}
	}
	return v
}

func (p *StatePlan) PlanAddresses() {
	// Closed algorithms own their preflight and may share a private block list.
	if p.Traversal != nil || p.Dispatch != nil || p.Scatter != nil {
		return
	}
	a := &AddressPlan{ops: make(map[addressSite]Access)}
	events := p.addressEvents(a)
	if p.Recovery != nil && p.planAffine(a, events) {
		p.Addresses = a
		return
	}
	entry, rom := p.windows(a, events)
	in := make([]bounds, len(events))
	seen := make([]bool, len(events))
	in[0], seen[0] = entry, true
	for changed := true; changed; {
		changed = false
		for i, b := range p.Blocks {
			if !seen[i] {
				continue
			}
			out := in[i].transfer(events[i], nil, rom)
			for _, j := range []int{b.Next, b.Taken} {
				if j <= 0 {
					continue
				}
				next := out
				if seen[j] {
					for k := range next {
						next[k] = min(in[j][k], next[k])
					}
				}
				if !seen[j] || next != in[j] {
					in[j], seen[j], changed = next, true, true
				}
			}
		}
	}
	a.Remaining = a.Checks
	for i, block := range events {
		in[i].transfer(block, a, rom)
	}
	p.Addresses = a
}
