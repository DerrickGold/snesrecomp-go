package gsu

import (
	"fmt"
	"io"
	"math/bits"
)

// One forward path to a counted backedge. Every conditional can leave
// through its other arm, including after a store aliases the branch input.
// Only complete trips are reserved. A side exit retires the actual prefix.
type guardedLoop struct {
	blocks       []*region
	exits        []regionEdge
	sinkSZ       bool
	steps, reads int
	locals       uint16
}

// Find a direct, forward route to the LOOP targeting head. Prefer a shorter
// path, with taken before fallthrough on ties. Do not use profile frequencies.
// Bound the search independently of the branch graph's number of paths.
func (p *Program) guardedLoopAt(head uint32) *guardedLoop {
	budget := 64
	var walk func(uint32, int, int) *guardedLoop
	walk = func(pc uint32, depth, remaining int) *guardedLoop {
		r := p.regions[pc]
		if budget == 0 || r == nil || depth == 0 || r.count > remaining ||
			r.exit != (operands{}) || r.division != nil || r.mask != nil {
			return nil
		}
		budget--
		var defs uint16
		reads := 0
		for _, o := range r.ops {
			// Keep observers and implicit register/board effects outside the
			// kernel. Only a proved, non-observing byte window can replace INC.
			if o.hook || o.fillLoop || o.plotLoop || o.op == 0xdf || o.op == 0x4c ||
				o.op == 0x4e || o.op == 0x9f && !o.q15 {
				return nil
			}
			writes := o.registerWrites()
			if writes&0xb000 != 0 { // R12, R13 or R15
				return nil
			}
			if writes&(1<<14) != 0 {
				if o.op != 0xde {
					return nil
				}
				reads++
			}
			defs |= writes
		}
		latch := false
		if r.delayed {
			branch := r.ops[len(r.ops)-2]
			latch = branch.op == 0x3c
			if !latch && (branch.op < 5 || branch.op > 15) {
				return nil
			}
		}
		var best *guardedLoop
		for _, e := range r.edges {
			if e.bulk || e.plotBridge {
				continue
			}
			if latch {
				if e.target == head && r.end != head {
					best = &guardedLoop{locals: 1 << 12}
					break
				}
				continue
			}
			if e.target <= pc {
				continue
			}
			path := walk(e.target, depth-1, remaining-r.count)
			if path != nil && (best == nil || path.steps < best.steps) {
				best = path
			}
		}
		if best == nil {
			return nil
		}
		best.blocks = append([]*region{r}, best.blocks...)
		best.steps += r.count
		best.reads += reads
		best.locals |= defs
		return best
	}
	s := walk(head, maxTailBlocks, maxTailSize)
	if s == nil || s.reads > streamScratch/2 {
		return nil
	}
	// Require a conditional path and real data movement. Ordinary fixed
	// streams and register-only loops have separate, cheaper plans.
	var conditional, load, store bool
	for _, r := range s.blocks {
		f := r.prefetch()
		conditional = conditional || f.taken != f.fall
		for _, o := range r.ops {
			if o.touchesRAM() {
				if o.op <= 0x3b || o.op == 0x90 || o.op >= 0xa0 && o.alt == 2 {
					store = true
				} else {
					load = true
				}
			}
		}
	}
	if !conditional || !store || !load && s.reads == 0 {
		return nil
	}
	return s
}

// EnableGuardedLoops keeps registers local across multi-block RAM loops.
// Each exit has a complete state, including its original delay slot and
// unmasked RAM latch. Reuse word pairs and reprove math in the new lifetime.
func (p *Program) EnableGuardedLoops() {
	if len(p.Report.GuardedLoops) != 0 {
		return
	}
	if p.removeRAMParity() {
		defer p.EnableRAMParity()
	}
	// A LOOP may link back to a head or fall through to the next case.
	// Only the backward edge (never the fallthrough) names a candidate.
	heads := make(map[uint32]bool)
	for pc, r := range p.regions {
		if r.delayed && r.ops[len(r.ops)-2].op == 0x3c {
			for _, e := range r.edges {
				if e.target < pc && e.target != r.end {
					heads[e.target] = true
				}
			}
		}
	}
	for _, op := range p.code {
		if !heads[op.pc] {
			continue
		}
		s := p.guardedLoopAt(op.pc)
		if s == nil || p.Report.GuardedInstructions+s.steps > tailCloneBudget {
			continue
		}
		// An existing loop tail gets first refusal at this entry. If it
		// always wins, an additional path can only inflate generated code.
		if t := p.regions[op.pc].tail; t != nil && t.head == op.pc && t.credit <= 2*s.steps {
			continue
		}
		live := tailLive{flagAll, true}
		for i := len(s.blocks) - 1; i >= 0; i-- {
			r := s.blocks[i]
			if f := r.prefetch(); f.taken != f.fall {
				// Even the uncommon exit is observable immediately.
				live = tailLive{flagAll, true}
			}
			block, in := r.loopBlock(s.locals, live, false)
			for j := range block.ops {
				o := &block.ops[j]
				o.stream = s.reads != 0
				o.edgeWrite = 0
				o.ram.localLatch = true
			}
			// A returned block may have carried unpublished values. The
			// loop flushes them before taking any original direct exit.
			// Do not reuse the private flag analysis edges below.
			for _, edge := range r.edges {
				if !edge.bulk && !edge.plotBridge && (i+1 == len(s.blocks) || edge.target != s.blocks[i+1].ops[0].pc) {
					s.exits = append(s.exits, edge)
				}
			}
			block.late = 0
			if branch := block.prefetch(); branch.taken != branch.fall {
				// The chosen successor runs unconditionally after this test
				// unless we leave the kernel. Defer a flag write until that
				// exit when its replacement in the successor is proved.
				next := s.blocks[i+1]
				pc := next.ops[0].pc
				block.edges = []regionEdge{{target: pc, count: next.count}}
				block.planExitFlags(map[uint32]*region{pc: next}, &Report{})
			} else {
				block.planSlotTest()
			}
			p.Report.Math.selectCopy(block, "guarded_loop")
			s.blocks[i], live = block, in
		}
		// LOOP's S/Z can be published once after a completed lap if
		// the slot cannot see them and every use or exit in the next
		// lap is preceded by a new definition. Side exits jump over it.
		last := s.blocks[len(s.blocks)-1]
		test, slot := last.ops[len(last.ops)-2], last.ops[len(last.ops)-1]
		uses, _ := slot.flags()
		s.sinkSZ = test.live&flagSZ != 0 && uses&flagSZ == 0 && live.flags&flagSZ == 0
		p.regions[op.pc].guarded = s
		p.Report.GuardedLoops = append(p.Report.GuardedLoops, op.pc)
		p.Report.GuardedInstructions += s.steps
	}
}

func (s *guardedLoop) emit(w io.Writer, incoming uint16) {
	head := s.blocks[0].ops[0].pc
	last := s.blocks[len(s.blocks)-1]
	line := func(format string, args ...any) { fmt.Fprintf(w, "            "+format+"\n", args...) }
	line("if (left >= %d && g->r[13] == 0x%04x && g->r[12] != 1) {", 2*s.steps, uint16(head))
	if s.reads != 0 {
		// Only plan a bounded resident window. An exit may leave bytes
		// unused, so this must never cause a bus transaction or page fill.
		limit := streamScratch / s.reads
		line("unsigned trips = g->r[12];")
		line("if (!trips || trips > %du) trips = %du;", limit, limit)
		line("if (trips * %du > left) trips = left / %du;", s.steps, s.steps)
		line("uint8_t bytes[%d];", limit*s.reads)
		line("if (sr_gsu_peek_rom_stream(g, bytes, trips * %du)) {", s.reads)
		line("const uint8_t *cursor = bytes;")
		line("uint8_t stream_byte = g->romdr;")
	}
	// Carried edge parameters can be newer than the published registers.
	for m := s.locals; m != 0; m &= m - 1 {
		n := bits.TrailingZeros16(m)
		if incoming&(1<<n) != 0 {
			line("uint16_t tmp%d = edge_r%d;", n, n)
		} else {
			line("uint16_t tmp%d = g->r[%d];", n, n)
		}
	}
	line("uint16_t last_addr = g->ramaddr;")
	line("uint32_t resume = 0x%06xu;", head)
	line("do {")
	line("SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_GUARDED, 0);", head)
	for i, r := range s.blocks {
		f := r.prefetch()
		line("{")
		line("SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_REGION, %d);", r.ops[0].pc, r.count)
		line("left -= %d;", r.count)
		for j, o := range r.ops {
			switch o.op {
			case 0x3c:
				line("--tmp12;")
				if !s.sinkSZ && o.live&flagSZ != 0 {
					line("fx_sz(g, tmp12);")
				}
				f.value = fmt.Sprintf("(tmp12 ? 0x%04x : 0x%04x)", uint16(head), uint16(last.end))
			case 0xde:
				o.pairStart = true
				o.emitAt(w, f.value)
				line("stream_byte = *cursor++;")
			default:
				r.emitOperation(w, j, f.value)
			}
		}
		if f.taken != f.fall {
			condition, exit := "taken", f.taken
			if s.blocks[i+1].ops[0].pc == f.taken {
				condition, exit = "!taken", f.fall
			}
			line("if (%s) {", condition)
			if r.late != 0 {
				r.emitLateFlags(w)
			}
			line("resume = 0x%06xu; goto publish_guarded_%02x;", exit, head)
			line("}")
		}
		line("}")
	}
	line("if (!tmp12) { resume = 0x%06xu; break; }", last.end)
	if s.reads != 0 {
		line("} while (--trips);")
	} else {
		line("} while (left >= %d);", s.steps)
	}
	if s.sinkSZ {
		line("fx_sz(g, tmp12);")
	}
	line("publish_guarded_%02x:", head)
	line("g->ramaddr = last_addr;")
	if s.reads != 0 {
		line("g->romdr = stream_byte;")
	}
	emitRegs(w, s.locals, "            g->r[%[1]d] = tmp%[1]d;\n")
	for _, edge := range s.exits {
		line("if (resume == 0x%06xu && left >= %d) goto block_%02x;", edge.target, edge.count, edge.target)
	}
	line("fx_next(g, resume);")
	line("break;")
	if s.reads != 0 {
		line("}")
	}
	line("}")
}
