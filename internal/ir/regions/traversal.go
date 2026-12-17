package regions

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// TraversalPlan preflights all arms, including nested calls, before the
// first guest write or mapper fetch. Entry bounds survive the backedge.
// Iteration bounds can fail only before a new iteration has started.
type TraversalPlan struct {
	Entry, Iteration []TraversalWindow `json:",omitempty"`
	Index            *Induction        `json:",omitempty"`
	TableReads       int
	InnerCycle       bool `json:",omitempty"`
}

type TraversalWindow struct {
	Kind       ir.SegKind
	Index      ir.Reg
	First, End uint32
	Write      bool
	High       bool
}

// The live header value is checked against the progression, even for an
// entry from outside the detected loop. Static seeds alone are insufficient.
type Induction struct {
	Reg              ir.Reg
	Min, Max, Stride uint32
}

func sameStatus(root, n *Node, borrow bool) bool {
	if !borrow {
		return n.PDepth == 0 && n.PStack == 0
	}
	return n.PDepth == root.PDepth && n.PStack == root.PStack
}

func canonicalLowRAM(ins []ir.Op) ([]ir.Op, bool) {
	var out []ir.Op
	for k, raw := range ins {
		var s *ir.SegRef
		var w int
		var r ir.Read
		var a ir.Write
		switch op := raw.(type) {
		case ir.Read:
			r = op
			s, w = &r.Seg, r.Width
		case ir.Write:
			a = op
			s, w = &a.Seg, a.Width
		default:
			continue
		}
		if s.Kind != ir.Long || s.Bank == nil || *s.Bank&0x40 != 0 || s.Index != nil || s.AddressParameter != nil ||
			w < 1 || w > 2 || s.Offset > 0x2000-uint32(w) {
			continue
		}
		s.Kind, s.Bank = ir.WorkRAM, nil
		if out == nil {
			out = slices.Clone(ins)
		}
		if s == &r.Seg {
			out[k] = r
		} else {
			out[k] = a
		}
	}
	return out, out != nil
}

func highTable(s ir.SegRef) bool {
	return (s.Kind == ir.AbsoluteBank || s.Kind == ir.Long) && s.Offset >= 0x8000
}

func (p *StatePlan) hasTable() bool {
	for _, b := range p.Blocks {
		for _, ins := range b.Body {
			for _, raw := range ins {
				if r, ok := raw.(ir.Read); ok && highTable(r.Seg) {
					return true
				}
			}
		}
	}
	return false
}

func (g *Graph) induction(l *IndexedLoop, p *StatePlan, in []indexFacts) *Induction {
	if l == nil || l.Repeat.TakeIf != 0 {
		return nil
	}
	// Only a unique latch can supply the next iteration's value.
	for i, b := range p.Blocks {
		if b.Next == 0 || b.Branch != nil && b.Taken == 0 && (b.Node != l.Latch || b.Depth != 0) {
			return nil
		}

		if b.Branch == nil || b.Taken != 0 {
			continue
		}
		// Re-establish the original index at the actual step, rather than
		// rejecting callees which save, reuse and restore the register.
		body := g.Nodes[l.Latch].Body
		end := len(body) - 1
		if l.Compare != nil {
			end--
		}
		step, end := latchStep(body[:end], l.Index, l.Compare != nil)
		if step == 0 || step != l.Step || end > len(b.Body) {
			return nil
		}
		state, depth := in[i], b.StackIn
		for _, ops := range b.Body[:end] {
			state.step(ops, &depth)
		}
		if !addressBase(ir.SegRef{Index: &l.Index}).invariant(state.changed) {
			return nil
		}
	}
	n := &g.Nodes[l.Latch]
	if n.Last.X != p.Root.X {
		return nil
	}
	limit := uint32(1) << (16 - 8*p.Root.X)
	switch {
	case l.Repeat.Flag == ir.N && l.Compare == nil && l.Step < 0 && uint32(-l.Step) <= limit/2 && l.Seed < limit/2:
		return &Induction{l.Index, 0, l.Seed, 1}
	case l.Repeat.Flag == ir.ZF && l.Compare != nil && l.Step > 0 && *l.Compare < limit && l.Seed < *l.Compare:
		step := uint32(l.Step)
		if (*l.Compare-l.Seed)%step == 0 && step&(step-1) == 0 {
			return &Induction{l.Index, l.Seed, *l.Compare - step, step}
		}
	}
	return nil
}

// A scalar index derived in the same block can have a smaller, independent
// bound. Stop at the defining operation, never propagate past a call or join.
func indexLimit(b StateNode, at int, r ir.Reg) (uint32, bool) {
	for at > 0 && !writesIndex([][]ir.Op{b.Body[at-1]}, r) {
		at--
	}
	if at == 0 {
		return 0, false
	}
	t, ok := single[ir.Transfer](b.Body[at-1])
	if !ok || t.Source != ir.A || t.Destination != r {
		return 0, false
	}
	shift := 0
	for i := at - 2; i >= 0 && shift < 16; i-- {
		ins := b.Body[i]
		if b.Widths[i] != 0 {
			break
		}
		if mask, reg, ok := immediateALU(ins, ir.And); ok && reg == ir.A && ins[0].(ir.ConstI).Width == 2 && ins[3].(ir.WriteReg).Width != 1 && mask <= 0xffff>>shift {
			return mask << shift, true
		}
		if len(ins) != 3 {
			break
		}
		read, a := ins[0].(ir.ReadReg)
		op, c := ins[1].(ir.Shift)
		write, d := ins[2].(ir.WriteReg)
		if !a || !c || !d || read.Reg != ir.A || op.Kind != ir.ASL || op.Width != 2 || write.Reg != ir.A || write.Width == 1 || read.Out != op.Src || op.Out != write.Src {
			break
		}
		shift++
	}
	return 0, false
}

func (g *Graph) planTraversal(p *StatePlan, cycle bool, l *IndexedLoop) bool {
	if p.Recovery != nil && len(p.Recovery.Restarts) != 0 {
		return false
	}
	if p.StackBytes == 0 && !cycle && !p.hasTable() {
		return false
	}
	in := p.indexInputs()
	ind := g.induction(l, p, in)
	t := &TraversalPlan{Index: ind, InnerCycle: cycle}
	a := &AddressPlan{NoRetry: true, ops: map[addressSite]Access{}}

	for i, b := range p.Blocks {
		if b.Next == Retry || b.Branch != nil && b.Taken == Retry {
			return false
		}
		facts, depth := in[i], b.StackIn
		for j, ops := range b.Body {
			if _, ok := ir.CallStackOp(ops); ok {
				facts.step(ops, &depth)
				continue
			}
			for k, v := range ops {
				var s ir.SegRef
				var width int
				store := false
				switch op := v.(type) {
				case ir.Read:
					s, width = op.Seg, op.Width
				case ir.Write:
					s, width, store = op.Seg, op.Width, true
				case ir.IncMem:
					s, width, store = op.Seg, op.Width, true
				default:
					facts.changed |= ir.RegionIndexWrites(v)
					continue
				}
				high := highTable(s)
				if high && store {
					return false
				}
				if high {
					t.TableReads++
				}
				if s.Kind != ir.Direct && s.Kind != ir.AbsoluteBank && !(s.Kind == ir.Long && high) && !(s.Kind == ir.WorkRAM && s.Index == nil && s.Offset+uint32(width) <= 0x2000) {
					return false
				}
				a.Checks++
				a.ops[addressSite{i, j, k}] = Access{Covered: true, BusRead: high}
				w := TraversalWindow{Kind: s.Kind, First: s.Offset, End: s.Offset + uint32(width), High: high, Write: store}
				list := &t.Entry
				if s.Index != nil {
					reg := *s.Index
					switch {
					case addressBase(s).invariant(facts.changed) && ind != nil && ind.Reg == reg:
						w.First += ind.Min
						w.End += ind.Max
					case p.Root.X == 1:
						w.End += 255
					case addressBase(s).invariant(facts.changed):
						w.Index = reg
						if !addressBase(s).invariant(p.Outputs) {
							list = &t.Iteration
						}
					default:
						limit, ok := indexLimit(b, j, reg)
						if !ok {
							return false
						}
						w.End += limit
					}
				}
				if w.End > 0x10000 || w.Kind == ir.Direct && w.End > 0x2000 {
					return false
				}
				mergeWindow(list, w)
			}
		}
	}
	p.Traversal, p.Addresses = t, a
	return true
}

func mergeWindow(list *[]TraversalWindow, w TraversalWindow) {
	for i := range *list {
		v := &(*list)[i]
		if v.Kind == w.Kind && v.High == w.High && v.Index == w.Index && v.Write == w.Write {
			v.First = min(v.First, w.First)
			v.End = max(v.End, w.End)
			return
		}
	}
	*list = append(*list, w)
}
