package regions

import (
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

// ReturnTable associates the low byte of a pushed PC with a function
// entry. Slot is the direct-page operand of PEI, not a physical address.
// High is a runtime guard, never an assertion about the contents of RAM.
type ReturnTable struct {
	Slot    uint32
	High    byte
	Targets map[byte]int
}

// PushedTable recovers a computed near return ending in STA dp; PEI (dp);
// RTS. The caller must require native binary mode, check PB and both bytes
// of the pushed word, and preserve the original path for all misses.
// This does not turn an observed table into an exhaustive set of roots.
func (p *Program) PushedTable(id int) *ReturnTable {
	if p == nil || p.graph == nil || id < 0 || id >= len(p.graph.Nodes) {
		return nil
	}
	g := p.graph
	n := &g.Nodes[id]
	if n.Return != "rts" || n.Last.M != 1 || n.Last.X > 1 ||
		n.Tail || n.Site != nil || n.Boundary != "" || n.StateBarrier ||
		n.Exit.Opaque || n.Exit.Indexed != nil || n.Exit.Call != nil ||
		len(n.External)+len(n.Next)+len(n.Exit.Edges) != 0 ||
		n.Start.Address>>16 != n.Last.Address>>16 || len(n.Body) < 4 {
		return nil
	}
	k := len(n.Body) - 3
	ret, ok := single[ir.Return](n.Body[k+2])
	if !ok || ret.Long || ret.Interrupt || ret.OwnFrameWord ||
		ret.SourcePC != nil && *ret.SourcePC != n.Last.Address {
		return nil
	}
	push, ok := single[ir.PushEffectiveAddress](n.Body[k+1])
	// PEI pushes the word it reads from the direct page. The store before
	// it has to supply the low byte of that word.
	word, bytes, reads := ir.ImplicitRead(push)
	if !ok || !reads || bytes != 2 || !plainDPOperand(push.Seg, ir.DPIndirect) || len(n.Body[k]) != 2 {
		return nil
	}
	store, ok := ir.StoreFacts(n.Body[k])
	w := store.Write
	if !ok || store.Immediate || store.Source.Reg != ir.A || w.Width != 1 ||
		!plainDPOperand(w.Seg, ir.Direct) || word.Offset != w.Seg.Offset {
		return nil
	}
	lows := returnLowBytes(n.Body[:k])
	if len(lows) < 4 || len(lows) > 32 {
		return nil
	}
	// Derive possible pages from function entries, not from the current
	// return site. RTS increments the 16-bit PC without carrying into PB.
	var pages [256]map[byte]int
	var ambiguous [256]bool
	for owner, f := range p.Functions {
		if owner < 0 || owner >= len(g.Nodes) || f == nil || f.Entry != owner {
			continue
		}
		target := &g.Nodes[owner]
		key := target.Start
		if target.Owner != owner || key.Address>>16 != n.Last.Address>>16 ||
			key.M != n.Last.M || key.X != n.Last.X || !sameStatus(n, target, true) ||
			target.Boundary != "" || target.StateBarrier || target.Exit.Opaque {
			continue
		}
		pc := ir.ReturnWord(key.Address)
		hi, lo := byte(pc>>8), byte(pc)
		if !lows[lo] {
			continue
		}
		if pages[hi] == nil {
			pages[hi] = make(map[byte]int, len(lows))
		}
		if _, duplicate := pages[hi][lo]; duplicate {
			ambiguous[hi] = true
		}
		pages[hi][lo] = owner
	}
	var result *ReturnTable
	for hi, targets := range pages {
		if ambiguous[hi] || len(targets) != len(lows) {
			continue
		}
		if result != nil {
			return nil
		}
		result = &ReturnTable{Slot: w.Seg.Offset, High: byte(hi), Targets: targets}
	}
	return result
}

func plainDPOperand(s ir.SegRef, kind ir.SegKind) bool {
	return s.Kind == kind && s.Offset <= 255 && s.Index == nil && s.Bank == nil && s.AddressParameter == nil
}

func returnImmediate(ins []ir.Op, kind ir.AluKind) (byte, bool) {
	f, ok := ir.ImmediateFacts(ins)
	return byte(f.Literal.Value), ok && !f.NZ && f.Literal.Width == 1 && f.Literal.Value <= 255 && f.Reg.Reg == ir.A && f.ALU.Kind == kind && f.Destination.Width != 2
}

func returnShift(ins []ir.Op) (ir.ShiftKind, int) {
	if run, ok := single[ir.ShiftRun](ins); ok && run.Width == 1 && (run.WriteWidth == 0 || run.WriteWidth == 1) &&
		(run.Kind == ir.ASL || run.Kind == ir.LSR) && run.Count > 0 && run.Count <= 8 {
		return run.Kind, run.Count
	}
	op, out, ok := ir.ShiftFacts(ins)
	if !ok || op.Width != 1 || (op.Kind != ir.ASL && op.Kind != ir.LSR) || out.Reg != ir.A || out.Width == 2 {
		return "", 0
	}
	return op.Kind, 1
}

// Enumerate the byte domain exactly. AND leaves carry unknown. A shift
// defines it for each input independently, including a shifted-out one.
func returnLowBytes(body [][]ir.Op) map[byte]bool {
	i := len(body) - 1
	add, adc := returnImmediate(body[i], ir.Add)
	carryIn := -1
	if adc {
		i--
		if i >= 0 {
			if flag, ok := single[ir.SetFlag](body[i]); ok && flag.Flag == ir.C && (flag.Value == 0 || flag.Value == 1) {
				carryIn = flag.Value
				i--
			}
		}
	}
	end := i
	for i >= 0 {
		_, n := returnShift(body[i])
		if n == 0 {
			break
		}
		i--
	}
	if i < 0 || adc && end == i && carryIn < 0 {
		return nil
	}
	mask, ok := returnImmediate(body[i], ir.And)
	if !ok {
		return nil
	}
	// Every input is one exact byte, so the shared evaluators return one
	// exact result. The caller requires binary mode.
	lows := map[byte]bool{}
	for input := uint32(0); input < 256; input++ {
		v := ir.ArithmeticBounds(ir.And, 1, value.Exactly(input), value.Exactly(uint32(mask)), -1, false)
		carry := uint32(0)
		for j := i + 1; j <= end; j++ {
			kind, n := returnShift(body[j])
			for ; n > 0; n-- {
				carry = ir.ShiftCarry(kind, 1, v.Min)
				v = ir.ShiftBounds(kind, 1, 1, v)
			}
		}
		if adc {
			if carryIn >= 0 {
				carry = uint32(carryIn)
			}
			v = ir.ArithmeticBounds(ir.Add, 1, v, value.Exactly(uint32(add)), int8(carry), false)
		}
		if !v.Known() {
			return nil
		}
		lows[byte(v.Min)] = true
	}
	return lows
}
