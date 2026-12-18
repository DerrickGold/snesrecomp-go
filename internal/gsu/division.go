package gsu

import (
	"fmt"
	"io"
)

// A restoring division step chooses between two LOOPs. Each ends with
// ROL R0 in its delay slot. Preserve the distinct fallthrough addresses
// even when the arithmetic result is identical.
type divisionLoop struct {
	divisor, quotient byte
	success, restored uint32
}

// Match complete regions rather than looking through raw bytes. Region
// planning already excludes hooks, missing labels and unsafe delay slots.
// Keep all three ordinary paths for alternate entries and short slices.
func (p *Program) findDivisionLoops() {
	match := func(r *region, ops ...byte) bool {
		if r == nil || !r.delayed || r.count != len(ops) || len(r.ops) != len(ops) {
			return false
		}
		for j, op := range ops {
			if r.ops[j].op != op {
				return false
			}
		}
		return true
	}
	for _, i := range p.code {
		// R0 is the partial remainder. R12, R13, R14 and R15 have
		// counter, target, ROM latch or prefetch effects.
		if i.op < 0x61 || i.op > 0x6b {
			continue
		}
		head := p.regions[i.pc]
		if !match(head, i.op, 0x0c, 1) { // SUB Rd, BCC restore, NOP
			continue
		}
		success := p.regions[head.end]
		if success == nil {
			continue
		}
		d, q := i.op&15, success.ops[0].op&15
		if q == 0 || q >= 12 || q == d || !match(success, 0x20|q, 4, 0x3c, 4) {
			continue // WITH Rq, ROL, LOOP, ROL
		}
		branch := head.ops[1]
		restore := p.regions[advance(branch.pc, branch.size+int(int8(branch.literal)))]
		if !match(restore, 0x50|d, 0x20|q, 0x50|q, 0x3c, 4) {
			continue // ADD Rd, WITH Rq, ADD Rq, LOOP, ROL
		}
		head.division = &divisionLoop{d, q, success.end, restore.end}
		p.Report.DivisionLoops = append(p.Report.DivisionLoops, i.pc)
	}
}

func (d *divisionLoop) emit(w io.Writer, pc uint32) {
	fmt.Fprintf(w, "            unsigned count = fx_division_loop(g, left, 0x%06xu, %d, %d, 0x%06xu, 0x%06xu);\n",
		pc, d.divisor, d.quotient, d.success, d.restored)
	fmt.Fprintf(w, "            if (count) { SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_DIVISION, count); left -= count; break; }\n", pc)
}

const divisionHelper = `
/* The linear entry guard also holds on linked edges, where g->pc may
 * still name a predecessor. Check R13 against the actual loop head.
 * Batch complete steps only. Short tails use ordinary instruction issue. */
static unsigned fx_division_loop(SrGsu *g, unsigned left, uint32_t head,
        unsigned d, unsigned q, uint32_t success, uint32_t restored) {
    if (left < 8 || g->r[13] != (uint16_t)head) return 0;
    const unsigned budget = left;
    unsigned n = g->r[12] ? g->r[12] : 65536u;
    const uint32_t divisor = (uint32_t)g->r[d] << 16;
    uint32_t pair = ((uint32_t)g->r[0] << 16) | g->r[q];
    uint32_t before, reduced;
    bool keep;
    do {
        before = pair;
        keep = pair >= divisor;
        reduced = keep ? pair - divisor : pair;
        pair = (reduced << 1) | keep;
        left -= 8u - keep; /* the no-borrow arm skips one ADD */
    } while (--n && left >= 8);
    g->r[0] = pair >> 16;
    g->r[q] = (uint16_t)pair;
    g->r[12] = (uint16_t)n;
    /* V survives from SUB or from doubling the old quotient.
     * The last ROL sets S/Z and shifts the reduced high word into C. */
    fx_flag(g, SR_GSU_V, keep ? (((before ^ divisor) & (before ^ reduced)) >> 31)
                              : ((before ^ pair) & 0x8000u));
    fx_flag(g, SR_GSU_C, reduced >> 31);
    fx_sz(g, g->r[0]);
    fx_next(g, n ? head : keep ? success : restored);
    return budget - left;
}
`
