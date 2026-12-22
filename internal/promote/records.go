package promote

import (
	"fmt"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// A compact cluster of indexed reads through DB. A snapshot is local to
// a leaf invocation. Require every other memory operand to be proven RAM,
// so no intervening operation can remap or patch the bytes in the span.
type recordSpan struct {
	index      ir.Reg
	first, end uint32
	reads      int
}

func (s *recordSpan) add(raw ir.Op) bool {
	op, ok := ir.IndexedBankRead(raw)
	if !ok {
		return false
	}
	seg := op.Seg
	if s.reads == 0 {
		s.index = *seg.Index
		s.first = seg.Offset
	}
	if *seg.Index != s.index {
		return false
	}
	s.first = min(s.first, seg.Offset)
	s.end = max(s.end, seg.Offset+uint32(op.Width))
	s.reads++
	return s.end-s.first <= 8
}

func (r *routine) recordSpan() *recordSpan {
	if !r.balancedLeaf() || r.writesDB {
		return nil
	}
	var span recordSpan
	for i := range r.Blocks {
		if !r.owned(i) {
			continue
		}
		valid := true
		f := r.checked(i)
		r.run(i, &f, func(_ *Instr, raw ir.Op, at *facts, _, _ uint8) {
			if change := ir.AddressChanges(raw); change.Barrier || change.DataBank {
				valid = false
				return
			}
			seg, width, ok := operand(raw)
			if !ok {
				return
			}
			p, ok := at.classify(seg, width)
			if ok && p.kind == placeRAM {
				return
			}
			if !ok || p.kind != placeBus || !span.add(raw) {
				valid = false
			}
		})
		if !valid {
			return nil
		}
	}
	if span.reads < 3 || r.writes&register(span.index, 0) != 0 {
		return nil
	}
	return &span
}

func (s *recordSpan) load(name string, offset uint32, width int) string {
	relative := offset - s.first
	if width == 1 {
		return fmt.Sprintf("%s[%d]", name, relative)
	}
	return fmt.Sprintf("sr_ram16(%s + %d)", name, relative)
}

// A caller may consume the rest of the same record after a normal
// return. Follow single-predecessor successors only. Stop at joins,
// calls, possible device accesses, or a change of bank or index.
func (r *routine) recordUsers(site int, rec *recordSpan) map[*Instr]bool {
	incoming := make([]int, len(r.Blocks))
	incoming[r.Entry]++
	for i, b := range r.Blocks {
		if !r.owned(i) {
			continue
		}
		for _, e := range b.Next {
			if e.Target >= 0 {
				incoming[e.Target]++
			}
		}
	}
	users := map[*Instr]bool{}
	var visit func(int, int)
	visit = func(i, depth int) {
		if depth > 4 || i <= site || incoming[i] != 1 || !r.owned(i) || r.calls[i].kind != callNone || r.Blocks[i].Poll != "" || r.yields(i) || r.in[i].free {
			return
		}
		f := r.checked(i)
		valid := true
		r.run(i, &f, func(ins *Instr, op ir.Op, at *facts, m, x uint8) {
			if !valid {
				return
			}
			_, def, ok := effects(op, m, x)
			if !ok || def&register(rec.index, 0) != 0 {
				valid = false
				return
			}
			changes := ir.AddressChanges(op)
			if changes.Barrier || changes.Pull || changes.Transfer || changes.NarrowIndex || changes.DataBank {
				valid = false
				return
			}
			seg, width, access := operand(op)
			if !access {
				return
			}
			if p, ok := at.classify(seg, width); ok && p.kind == placeRAM {
				return
			}
			span := *rec
			if !span.add(op) || span.first != rec.first || span.end != rec.end {
				valid = false
				return
			}
			users[ins] = true
		})
		if !valid {
			return
		}
		for _, e := range r.Blocks[i].Next {
			if e.Target >= 0 && e.X == r.Blocks[i].X && !r.mismatched(i, e.Target) {
				visit(e.Target, depth+1)
			}
		}
	}
	for _, e := range r.Blocks[site].Next {
		if e.X == r.Blocks[site].X {
			visit(e.Target, 1)
		}
	}
	return users
}
