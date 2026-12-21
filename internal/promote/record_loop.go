package promote

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// recordLoop proves that every path from one execution of the call to
// the next advances by exactly one record without changing DB or mapping.
// Exits that never reach the call again need no constraints. A handback
// discards the local copy, so resuming never uses a previous invocation.
func (r *routine) recordLoop(site int, rec *recordSpan, users map[*Instr]bool) bool {
	if r.Blocks[site].X != 0 || r.calls[site].target.Key.X != 0 {
		return false
	}
	pred := make([][]int, len(r.Blocks))
	for i, b := range r.Blocks {
		if !r.owned(i) {
			continue
		}
		for _, e := range b.Next {
			if e.Target >= 0 {
				pred[e.Target] = append(pred[e.Target], i)
			}
		}
	}
	back := make([]bool, len(pred))
	back[site] = true
	queue := []int{site}
	for j := 0; j < len(queue); j++ {
		for _, i := range pred[queue[j]] {
			if !back[i] {
				back[i] = true
				queue = append(queue, i)
			}
		}
	}
	step := int(rec.end - rec.first)
	moved := map[int]int{site: 0}
	queue = queue[:1]
	returns := false
	for j := 0; j < len(queue); j++ {
		i := queue[j]
		b := &r.Blocks[i]
		if b.X != 0 || (i != site && r.calls[i].kind != callNone) || b.Table != nil || b.Indirect != 0 ||
			b.Poll != "" || r.yields(i) || r.in[i].free || b.movesStack() || b.pullsP() {
			return false
		}
		delta := moved[i]
		f := r.checked(i)
		valid := true
		r.run(i, &f, func(ins *Instr, op ir.Op, at *facts, m, x uint8) {
			_, def, ok := effects(op, m, x)
			if !ok || x != 0 {
				valid = false
				return
			}
			switch v := op.(type) {
			case ir.BlockMove, ir.Break:
				valid = false
			case ir.PullReg:
				if v.Reg == ir.DB {
					valid = false
				}
			case ir.WriteReg:
				if v.Reg == ir.DB {
					valid = false
				}
			}
			if def&register(rec.index, 0) != 0 {
				inc, ok := op.(ir.IncReg)
				if !ok || inc.Reg != rec.index || inc.Delta != 1 {
					valid = false
					return
				}
				delta++
			}
			if seg, width, ok := operand(op); ok {
				if _, read := op.(ir.Read); read && users[ins] && delta == 0 {
					return
				}
				p, known := at.classify(seg, width)
				if !known || p.kind != placeRAM {
					valid = false
				}
			}
		})
		if !valid || delta > step || (i == site && delta != 0) {
			return false
		}
		for _, e := range b.Next {
			n := e.Target
			if n < 0 || !back[n] {
				continue
			}
			if e.X != 0 || r.mismatched(i, n) {
				return false
			}
			if n == site {
				if delta != step {
					return false
				}
				returns = true
			} else if old, ok := moved[n]; ok {
				if old != delta {
					return false
				}
			} else {
				moved[n] = delta
				queue = append(queue, n)
			}
		}
	}
	return returns
}

const recordWindow = 32

// Copy at most a cache line. Never retain a pointer into a pageable
// mapping. An unsuccessful peek leaves the scalar path in control.
func (w *writer) advanceWindow(rec *recordSpan) {
	width := int(rec.end - rec.first)
	count := recordWindow / width
	size := count * width
	index := indexName(rec.index)
	w.line("if (remaining) {")
	w.line("saved += %d; --remaining;", width)
	w.line("} else {")
	w.line("saved = window;")
	w.line("ready = %s + %du <= 0x10000u && sr_bus_peek_rom_span(((uint32)cpu->DB << 16) + %s + %du, window, %du);", index, rec.first+uint32(size), index, rec.first, size)
	w.line("if (ready) remaining = %du;", count-1)
	w.line("}")
}
