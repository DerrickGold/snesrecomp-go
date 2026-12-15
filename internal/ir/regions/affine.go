package regions

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// Displacements are relative to the start of this iteration. A non-affine
// definition on any incoming path invalidates a subsequent use at the join.
type displacement struct {
	lo, hi  int
	unknown bool
}

type affineSpan struct {
	first, end  int
	lo, hi      int
	used, write bool
}

// planAffine preflights all accesses in a closed iteration. Only after every
// check passes may it issue observable mapper reads or omit the undo log.
// It never carries a range across the loop backedge.
func (p *StatePlan) planAffine(a *AddressPlan, events [][]addressEvent) bool {
	if p.StackBytes != 0 || a.Checks == 0 {
		return false
	}
	incoming := make([]int, len(events))
	loop, stepped := false, false
	for i, b := range p.Blocks {
		for _, e := range events[i] {
			if e.pointer {
				return false
			}
			stepped = stepped || e.delta != 0
		}
		for arm, dst := range [2]int{b.Next, b.Taken} {
			if arm == 1 && b.Branch == nil {
				continue
			}
			switch {
			case dst == Retry:
				return false
			case dst == 0:
				loop = true
			case dst > 0:
				incoming[dst]++
			}
		}
	}
	if !stepped {
		return false
	}
	type offsets [bases]displacement
	in := make([]offsets, len(events))
	seen := make([]bool, len(events))
	queue := []int{0}
	var spans [bases]affineSpan
	checks := 0
	for idx := 0; idx < len(queue); idx++ {
		i := queue[idx]
		cur := in[i]
		for _, e := range events[i] {
			if e.kill != 0 {
				for id := directX; id < bases; id++ {
					if !id.invariant(e.kill) {
						d := &cur[id]
						d.unknown = d.unknown || e.delta == 0
						d.lo += e.delta
						d.hi += e.delta
					}
				}
				continue
			}
			checks++
			if e.fixed {
				continue
			}
			d := cur[e.base]
			if d.unknown {
				return false
			}
			w := &spans[e.base]
			if !w.used || int(e.first)+d.lo < w.first {
				w.first = int(e.first) + d.lo
			}
			if !w.used || int(e.end)+d.hi > w.end {
				w.end = int(e.end) + d.hi
			}
			w.used = true
			w.lo = min(w.lo, d.lo)
			w.hi = max(w.hi, d.hi)
			w.write = w.write || e.store
		}
		b := p.Blocks[i]
		for arm, dst := range [2]int{b.Next, b.Taken} {
			if dst <= 0 || arm == 1 && b.Branch == nil {
				continue
			}
			if !seen[dst] {
				in[dst] = cur
				seen[dst] = true
			} else {
				for j, d := range cur {
					v := &in[dst][j]
					v.lo = min(v.lo, d.lo)
					v.hi = max(v.hi, d.hi)
					v.unknown = v.unknown || d.unknown
				}
			}
			incoming[dst]--
			if incoming[dst] == 0 {
				queue = append(queue, dst)
			}
		}
	}
	if len(queue) != len(events) || checks != a.Checks {
		return false
	}
	limit := 65535
	if p.Root.X != 0 {
		limit = 255
	}
	var rom [bases]bool
	var entry, iteration []AddressWindow
	affine := false
	for j, s := range spans {
		if !s.used {
			continue
		}
		if s.hi-s.lo > limit {
			return false
		}
		id := base(j)
		w := AddressWindow{Direct: id < bankX, Index: id.index(), Bias: uint32(-s.lo),
			First: uint32(s.first - s.lo), End: uint32(s.end - s.lo)}
		if s.hi != 0 {
			w.Bounded = true
			w.Upper = uint32(limit - s.hi)
		}
		affine = affine || s.lo != 0 || s.hi != 0
		w.ReadOnlyROM = !w.Direct && !s.write && p.Root.X == 0
		rom[j] = w.ReadOnlyROM
		if loop && !id.invariant(p.Outputs) {
			iteration = append(iteration, w)
		} else {
			entry = append(entry, w)
		}
	}
	if !affine && len(iteration) == 0 {
		return false
	}
	a.Affine, a.NoRetry, a.WideUndo = true, true, false
	a.Entry, a.Iteration = entry, iteration
	for _, block := range events {
		for _, e := range block {
			if e.kill == 0 {
				a.ops[e.site] = Access{Covered: true, BusRead: !e.fixed && rom[e.base]}
			}
		}
	}
	return true
}

// indexStep accepts a direct step or an equal-width trip through A. Keep
// the arithmetic and flags intact. Only its effect on the address is used.
func (p *StatePlan) indexStep(b StateNode, j int, op ir.Op) int {
	if step, ok := op.(ir.IncReg); ok && (step.Delta == 1 || step.Delta == -1) {
		return step.Delta
	}
	back, ok := op.(ir.Transfer)
	if !ok || back.Source != ir.A || !p.Binary || p.StackBytes != 0 || j < 3 || len(b.Widths) != len(b.Body) {
		return 0
	}
	for i := j - 3; i <= j; i++ {
		if b.Widths[i] != p.Root.X || i != j-1 && len(b.Body[i]) != 1 {
			return 0
		}
	}
	start, ok := b.Body[j-3][0].(ir.Transfer)
	if !ok || start.Source != back.Destination || start.Destination != ir.A {
		return 0
	}
	carry, ok := b.Body[j-2][0].(ir.SetFlag)
	if !ok || carry.Flag != ir.C {
		return 0
	}
	math := b.Body[j-1]
	if len(math) != 4 {
		return 0
	}
	imm, ok1 := math[0].(ir.ConstI)
	load, ok2 := math[1].(ir.ReadReg)
	alu, ok3 := math[2].(ir.Alu)
	dest, ok4 := math[3].(ir.WriteReg)
	width := 2 - int(p.Root.X)
	if !ok1 || !ok2 || !ok3 || !ok4 || load.Reg != ir.A || dest.Reg != ir.A || (dest.Width != 0 && dest.Width != width) ||
		alu.Width != width || imm.Width != width || alu.Out == nil || dest.Src != *alu.Out || alu.LHS != load.Out || alu.RHS != imm.Out || imm.Out == load.Out {
		return 0
	}
	delta := int(int16(imm.Value))
	if width == 1 {
		delta = int(int8(imm.Value))
	}
	if alu.Kind == ir.Add && carry.Value == 0 {
		return delta
	}
	if alu.Kind == ir.Sub && carry.Value == 1 {
		return -delta
	}
	return 0
}
