package gsu

import (
	"fmt"
	"io"
)

type romPair struct {
	count               int
	dst                 byte
	word, mergeHigh, sz bool
}

// Only consume selectors, whose effects have already been folded into
// GETB's operands. Do not cross a second entry into a shared suffix.
func (r *region) pairGET(start int) int {
	for j := start; j < len(r.ops) && j != r.joinAt; j++ {
		o := r.ops[j]
		if o.hook || o.slot || o.q15 {
			break
		}
		switch op := o.op; {
		case op == 0xef:
			return j
		case op >= 0x10 && op < 0x20 && !o.with,
			op >= 0x20 && op < 0x30, op >= 0x3d && op < 0x40,
			op >= 0xb0 && op < 0xc0 && !o.with:
			continue
		}
		break
	}
	return -1
}

// A single granted straight path must own both latch writes. A short
// budget instead enters a separately planned slice or single-step code.
// There is no lookahead across a callback, bank change or scheduling exit.
func (r *region) matchROMPair(j int) romPair {
	o := r.ops[j]
	// Require a real R14 write, not just an active destination selector.
	// ROL, MOVES and MERGE publish flags after the first read.
	// Keep those on the ordinary path. The helper handles the delayed
	// S/Z of INC and DEC and the other operations publish before latching.
	if o.slot || o.hook || o.q15 || o.deferFlags || o.control() || o.registerWrites()&(1<<14) == 0 ||
		o.op == 4 || o.op == 0x70 || (o.op >= 0xb0 && o.op <= 0xbf) {
		return romPair{}
	}
	first := r.pairGET(j + 1)
	if first < 0 || first+1 >= len(r.ops) || first+1 == r.joinAt {
		return romPair{}
	}
	get, inc := r.ops[first], r.ops[first+1]
	if get.dst >= 14 || inc.op != 0xde || inc.slot || inc.hook || inc.deferFlags {
		return romPair{}
	}
	p := romPair{count: first + 2 - j, dst: get.dst, sz: inc.live&flagSZ != 0}
	if get.alt != 0 {
		// ALT1 GETBH can complete an earlier low byte while INC prefetches
		// the next value. Only merge into the source itself. In particular
		// an R14/R15 destination would relatch or redirect the fetch.
		if get.alt != 1 || get.src != get.dst {
			return romPair{}
		}
		p.mergeHigh = true
		return p
	}
	// GETBH merges the new latch with the low byte of its source.
	// When it reuses the destination we can return the complete word.
	if next := r.pairGET(first + 2); next >= 0 {
		hi := r.ops[next]
		if hi.alt == 1 && hi.src == get.dst && hi.dst == get.dst {
			p.count = next + 1 - j
			p.word = true
		}
	}
	return p
}

func (r *region) romPairCount(j int) int {
	return r.matchROMPair(j).count
}

func (r *region) emitROMPair(w io.Writer, j int) int {
	p := r.matchROMPair(j)
	if p.count == 0 {
		return 0
	}
	// Reuse the ordinary address calculation and its live arithmetic
	// flags. Replace only the final ROM latch with the paired operation.
	op := r.ops[j]
	fmt.Fprintf(w, "            SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_ROM_PAIR, 0);\n", op.pc)
	op.pairStart = true
	updates := "0"
	if p.sz {
		updates = "SR_GSU_PAIR_FINAL_SZ"
	}
	if op.op == 0xde || op.op == 0xee {
		// The reader sees the old flags at the first latch. Do not
		// eagerly assign S/Z when emitting just the address calculation.
		op.live &^= flagSZ
		updates += " | SR_GSU_PAIR_FIRST_INC_DEC"
	}
	op.emit(w)
	cast := ""
	if p.mergeHigh {
		updates += " | SR_GSU_PAIR_MERGE_HIGH"
	} else if !p.word {
		cast = "(uint8_t)"
	}
	fmt.Fprintf(w, "            g->r[%d] = %ssr_gsu_linear_rom_pair(g, %d, %s);\n", p.dst, cast, p.dst, updates)
	return p.count
}
