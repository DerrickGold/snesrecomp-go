package gsu

import (
	"fmt"
	"io"
	"math/bits"
	"sort"
)

// A counted loop with a fixed number of INC R14 latches each trip.
// Capture precisely those bytes in private scratch, leaving the initial
// ROMDR alone. No borrowed page pointer survives another cart read.
type romStream struct {
	blocks       []*region
	steps, reads int
	counter      byte
	loop         bool
	locals       uint16
}

const (
	streamScratch     = 48
	streamCloneBudget = 512 // guest instructions per translation
)

func (p *Program) romStreamAt(pc uint32) *romStream {
	s := &romStream{}
	// The only delayed transfer is the backedge. Fallthrough regions
	// do not cross dispatch functions or leave a pending selector.
	for next := pc; ; {
		r := p.regions[next]
		if r == nil || r.exit != (operands{}) || r.division != nil ||
			len(s.blocks) >= 8 || s.steps+r.count > 128 || p.group(next) != p.group(pc) {
			return nil
		}
		s.blocks = append(s.blocks, r)
		s.steps += r.count
		if r.delayed {
			break
		}
		if r.end <= next || len(r.edges) != 1 || r.edges[0].target != r.end {
			return nil
		}
		next = r.end
	}
	last := s.blocks[len(s.blocks)-1]
	branch := &last.ops[len(last.ops)-2]
	var decrement *nativeOp
	switch branch.op {
	case 0x3c:
		// R13 is dynamic. Require a known direct edge AND verify its
		// actual value at entry. No other operation may change R12/R13.
		found := false
		for _, e := range last.edges {
			if e.target == pc && !e.bulk && pc != last.end {
				found = true
			}
		}
		if !found {
			return nil
		}
		s.loop, s.counter = true, 12
	case 8:
		// A single DEC immediately before BNE determines the exact
		// iteration count, including 65536 when the counter starts at zero.
		if advance(branch.pc, 2+int(int8(branch.literal))) != pc || pc == last.end || len(last.ops) < 3 {
			return nil
		}
		decrement = &last.ops[len(last.ops)-3]
		if decrement.op < 0xe0 || decrement.op >= 0xee || decrement.delta != -1 {
			return nil
		}
		s.counter = decrement.op & 15
	default:
		return nil
	}
	var implicit uint16
	for _, r := range s.blocks {
		for j := range r.ops {
			o := &r.ops[j]
			// A fill at the end of a larger LOOP cannot self-repeat
			// when R13 was checked against the enclosing head.
			if o.hook || o.plotLoop || (o.fillLoop && (!s.loop || o.pc == pc)) ||
				o.op == 0x4c || o.op == 0x4e || o.op == 0xdf {
				return nil
			}
			writes := o.registerWrites()
			if o.op == 0x9f && !o.q15 {
				implicit |= 1<<4 | 1<<6
			}
			if writes&(1<<15) != 0 || writes&(1<<s.counter) != 0 && o != decrement ||
				s.loop && writes&(1<<13) != 0 {
				return nil
			}
			if writes&(1<<14) != 0 {
				if o.op != 0xde {
					return nil
				}
				s.reads++
			}
			s.locals |= writes
		}
	}
	if s.reads == 0 || s.reads > streamScratch/2 || implicit&(1<<s.counter) != 0 {
		return nil
	}
	s.locals &^= implicit
	s.locals |= 1 << s.counter
	return s
}

// EnableROMStreams offers extra native loop copies after the ordinary
// register, pair and tail plans. Leave them off unless a target benefits.
func (p *Program) EnableROMStreams() {
	if len(p.Report.ROMStreams) > 0 {
		return
	}
	if p.removeRAMParity() {
		defer p.EnableRAMParity()
	}
	var candidates []*romStream
	for _, i := range p.code {
		r := p.regions[i.pc]
		if r == nil || !r.linked {
			continue
		}
		if s := p.romStreamAt(i.pc); s != nil {
			candidates = append(candidates, s)
		}
	}
	// Prefer more folded ROM latches per cloned instruction. Ties
	// retain guest PC order and require no execution feedback.
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		return a.reads*b.steps > b.reads*a.steps
	})
	for _, s := range candidates {
		r := s.blocks[0]
		if p.Report.StreamInstructions+s.steps > streamCloneBudget {
			continue
		}
		// The original scalar labels and ordinary regions still cover
		// every partial grant, callback, and arbitrary interior entry.
		live := tailLive{flagAll, true}
		for j := len(s.blocks) - 1; j >= 0; j-- {
			s.blocks[j], live = s.blocks[j].loopBlock(s.locals, live, true)
			p.Report.Math.selectCopy(s.blocks[j], "rom_stream")
		}
		r.stream = s
		p.Report.ROMStreams = append(p.Report.ROMStreams, r.ops[0].pc)
		p.Report.StreamInstructions += s.steps
	}
}

func (s *romStream) emit(w io.Writer) {
	pc := s.blocks[0].ops[0].pc
	last := s.blocks[len(s.blocks)-1]
	line := func(pattern string, args ...any) { fmt.Fprintf(w, "            "+pattern+"\n", args...) }
	guard := ""
	if s.loop {
		guard = fmt.Sprintf(" && g->r[13] == 0x%04x", uint16(pc))
	}
	line("if (left >= %d && g->r[%d] != 1%s) {", 2*s.steps, s.counter, guard)
	line("unsigned trips = g->r[%d];", s.counter)
	limit := streamScratch / s.reads
	line("if (!trips || trips > %du) trips = %du;", limit, limit)
	line("if (trips * %du > left) trips = left / %du;", s.steps, s.steps)
	line("uint8_t bytes[%d];", limit*s.reads)
	line("if (sr_gsu_linear_rom_stream(g, bytes, trips * %du)) {", s.reads)
	line("const uint8_t *cursor = bytes;")
	line("uint8_t stream_byte = g->romdr;")
	line("left -= trips * %du;", s.steps)
	for m := s.locals; m != 0; m &= m - 1 {
		n := bits.TrailingZeros16(m)
		line("uint16_t tmp%d = g->r[%d];", n, n)
	}
	line("do {")
	line("SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_ROM_STREAM, 0);", pc)
	slotPC := fmt.Sprintf("(tmp%d ? 0x%04x : 0x%04x)", s.counter, uint16(pc), uint16(last.end))
	for _, r := range s.blocks {
		line("{")
		line("SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_REGION, %d);", r.ops[0].pc, r.count)
		for j, o := range r.ops {
			switch o.op {
			case 0x3c:
				line("--tmp12;")
				if o.live&flagSZ != 0 {
					line("fx_sz(g, tmp12);")
				}
			case 8:
				// DEC already produced the induction variable.
			case 0xde:
				o.pairStart = true
				o.emitAt(w, slotPC)
				line("stream_byte = *cursor++;")
			default:
				r.emitOperation(w, j, slotPC)
			}
		}
		line("}")
	}
	line("} while (--trips);")
	line("g->romdr = stream_byte;")
	for m := s.locals; m != 0; m &= m - 1 {
		n := bits.TrailingZeros16(m)
		line("g->r[%d] = tmp%d;", n, n)
	}
	for _, e := range last.edges {
		if e.bulk {
			continue
		}
		cond := ""
		if e.target != pc {
			cond = "!"
		}
		line("if (%stmp%d && left >= %d) goto block_%02x;", cond, s.counter, e.count, e.target)
	}
	line("fx_next(g, tmp%d ? 0x%06xu : 0x%06xu);", s.counter, pc, last.end)
	line("break;")
	line("}")
	line("}")
}
