package gsu

import (
	"fmt"
	"io"
)

// A mask walk consumes one bit per step. The conditional path draws one
// pixel then cancels PLOT's automatic X advance. The final branch slot
// advances X on both arms. No assumption about mask width or trip count.
type maskLoop struct {
	right, invert bool
	counter       byte
	step          int
	end           uint32
	resumeCount   int
}

func maskAt(regions map[uint32]*region, pc uint32) *maskLoop {
	plain := func(r *region, n int, delayed bool) bool {
		if r == nil || r.count != n || len(r.ops) != n || r.delayed != delayed || r.exit != (operands{}) {
			return false
		}
		for _, o := range r.ops {
			if o.hook || o.operands != (operands{}) {
				return false
			}
		}
		return true
	}
	head := regions[pc]
	if !plain(head, 3, true) {
		return nil
	}
	shift, branch := head.ops[0].op, head.ops[1].op
	if (shift != 0x50 && shift != 3) || (branch != 12 && branch != 13) || head.ops[2].op != 1 {
		return nil
	}
	to := func(r *region, target uint32) bool {
		f := r.prefetch()
		return f.taken != f.fall && f.taken == target
	}
	draw := regions[head.end]
	if !plain(draw, 2, false) || draw.ops[0].op != 0x4c || draw.ops[1].op != 0xe1 || !to(head, draw.end) {
		return nil
	}
	latch := regions[draw.end]
	if !plain(latch, 3, true) || latch.ops[1].op != 8 || !to(latch, pc) {
		return nil
	}
	// R0 is the mask, R1/R2 are coordinates. Leave all special registers
	// (loop, ROM latch and PC) to their normal paths.
	dec, slot := latch.ops[0].op, latch.ops[2].op
	if dec < 0xe3 || dec > 0xeb || (slot != 0xd1 && slot != 0xe1) {
		return nil
	}
	step := 1
	if slot == 0xe1 {
		step = -1
	}
	m := &maskLoop{right: shift == 3, invert: branch == 13, counter: dec & 15, step: step, end: latch.end}
	// Follow only pre-existing edges. This guarantees that the target
	// label lives with the head even if the loop is outlined separately.
	// Enter the ordinary block with published registers, so it cannot
	// depend on forwarded parameters from the scalar latch.
	for _, edge := range head.edges {
		if edge.target == draw.end && !edge.bulk {
			for _, exit := range latch.edges {
				if exit.target == latch.end && !exit.bulk {
					m.resumeCount = exit.count
				}
			}
		}
	}
	return m
}

// EnableMaskLoops requires both paths and the latch to be free of hooks.
// Ordinary entries, including carried values and prefix joins,
// remain available when control enters in the middle of the operation.
func (p *Program) EnableMaskLoops() {
	if p.removeRAMParity() {
		defer p.EnableRAMParity()
	}
	for _, i := range p.code {
		if i.op != 0x50 && i.op != 3 {
			continue
		}
		r := p.regions[i.pc]
		if r == nil || r.mask != nil {
			continue
		}
		if m := maskAt(p.regions, i.pc); m != nil {
			r.mask = m
			p.Report.MaskLoops = append(p.Report.MaskLoops, i.pc)
		}
	}
}

// Charge exactly the executed arm (6 or 8) and retain the final step's
// flags. PLOT reads X, Y and pixel controls only. Calling the shared pixel
// operation in order also preserves partially written planar tile queues.
func (m *maskLoop) emit(w io.Writer, pc uint32) {
	bit, shift := "0x8000u", "before << 1"
	if m.right {
		bit, shift = "1u", "before >> 1"
	}
	test := "!="
	if m.invert {
		test = "=="
	}
	fmt.Fprint(w, "            if (left >= 8) {\n")
	fmt.Fprintf(w, "                uint16_t bits = g->r[0], n = g->r[%d], before;\n", m.counter)
	fmt.Fprint(w, "                unsigned spent = 0;\n                do {\n                    before = bits;\n")
	fmt.Fprintf(w, "                    bits = (uint16_t)(%s);\n                    if ((before & %s) %s 0) {\n", shift, bit, test)
	fmt.Fprint(w, "                        sr_gsu_plot(g);\n                        spent += 2;\n                    }\n")
	fmt.Fprintf(w, "                    g->r[1] = (uint16_t)(g->r[1] + (%d));\n", m.step)
	fmt.Fprint(w, "                    spent += 6;\n                } while (--n && left - spent >= 8);\n")
	if m.right {
		fmt.Fprintln(w, "                fx_flag(g, SR_GSU_C, before & 1);")
	} else {
		fmt.Fprintln(w, "                (void)fx_sum_cv(g, before, before, 0);")
	}
	fmt.Fprintf(w, "                g->r[0] = bits; g->r[%d] = n;\n", m.counter)
	fmt.Fprintln(w, "                fx_sz(g, g->r[1]);")
	fmt.Fprintf(w, "                SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_MASK, spent);\n", pc)
	fmt.Fprintln(w, "                left -= spent;")
	if m.resumeCount != 0 {
		fmt.Fprintf(w, "                if (!n && left >= %d) goto block_%02x;\n", m.resumeCount, m.end)
	}
	fmt.Fprintf(w, "                fx_next(g, n ? 0x%06xu : 0x%06xu);\n", pc, m.end)
	fmt.Fprint(w, "                break;\n            }\n")
}
