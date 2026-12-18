package gsu

import (
	"fmt"
	"io"
	"math/bits"
	"sort"
)

// An acyclic suffix of a counted loop. All arms stay on direct native
// edges and converge on a single LOOP and slot. The next head executes
// under the same grant. The original regions remain available at every
// entry, including for the last iteration and partial grants.
type loopTail struct {
	blocks          []*region
	head            uint32
	credit, size    int
	locals, publish uint16
}

const (
	maxTailBlocks   = 12
	maxTailSize     = 96
	tailCloneBudget = 256 // guest instructions across the entire translation
)

// Never hide state from callbacks, change RAM windows or bypass bulk
// helpers. A selector naming R14 need not write it. Check the resolved
// destination, including WITH, MOVES and ALT immediate forms.
func (o nativeOp) tailSafe() bool {
	return !o.hook && !o.fillLoop && !o.plotLoop && o.op != 0x4c &&
		o.op != 0x4e && o.op != 0xdf && o.registerWrites()&0xf000 == 0
}

// Follow only strictly forward edges until LOOP. Missing arms, mismatched
// terminals and indirect transfers invalidate the entire candidate.
func (p *Program) loopTailAt(root uint32) *loopTail {
	t := &loopTail{}
	costs := map[uint32]int{}
	var terminal *region
	var visit func(uint32) int
	visit = func(pc uint32) int {
		if costs[pc] != 0 {
			return costs[pc]
		}
		r := p.regions[pc]
		if r == nil || r.exit != (operands{}) || r.division != nil ||
			len(t.blocks) == maxTailBlocks || t.size+r.count > maxTailSize {
			return 0
		}
		for _, o := range r.ops {
			if !o.tailSafe() {
				return 0
			}
		}
		t.blocks = append(t.blocks, r)
		t.size += r.count
		arms := 1
		if r.delayed {
			op := r.ops[len(r.ops)-2].op
			switch {
			case op == 0x3c:
				if terminal != nil {
					return 0
				}
				terminal = r
				for _, e := range r.edges {
					if !e.bulk && e.target <= root && e.target != r.end && p.regions[e.target].division == nil {
						t.head = e.target
						costs[pc] = r.count + e.count
						return costs[pc]
					}
				}
				return 0
			case op >= 5 && op <= 15:
				f := r.prefetch()
				if f.taken != f.fall {
					arms = 2
				}
			default:
				return 0
			}
		}
		if len(r.edges) != arms {
			return 0
		}
		longest := 0
		for _, e := range r.edges {
			if e.bulk || e.target <= pc {
				return 0
			}
			n := visit(e.target)
			if n == 0 {
				return 0
			}
			longest = max(longest, n)
		}
		costs[pc] = r.count + longest
		return costs[pc]
	}
	t.credit = visit(root)
	if t.credit == 0 || terminal == nil || len(t.blocks) < 2 || t.size < 8 {
		return nil
	}
	sort.Slice(t.blocks, func(i, j int) bool { return t.blocks[i].ops[0].pc < t.blocks[j].ops[0].pc })
	return t
}

func (p *Program) planLoopTails() {
	// Keep a single graph per LOOP. A full cycle also keeps values
	// local across iterations. Then prefer graphs that eliminate the
	// most intervening region exits under a bounded clone budget.
	// Original PC order breaks ties independently of map order.
	var candidates []*loopTail
	for _, i := range p.code {
		if p.regions[i.pc] != nil {
			if t := p.loopTailAt(i.pc); t != nil {
				candidates = append(candidates, t)
			}
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		fullA, fullB := a.blocks[0].ops[0].pc == a.head, b.blocks[0].ops[0].pc == b.head
		if fullA != fullB {
			return fullA
		}
		if len(a.blocks) != len(b.blocks) {
			return len(a.blocks) > len(b.blocks)
		}
		return a.size > b.size
	})
	selected := map[uint32]bool{}
	for _, t := range candidates {
		end := t.blocks[len(t.blocks)-1].ops[0].pc
		if selected[end] || p.Report.TailInstructions+t.size > tailCloneBudget {
			continue
		}
		selected[end] = true
		first := t.blocks[0]
		t.plan(p.regions[t.head])
		if p.Report.Math != nil {
			for _, block := range t.blocks {
				p.Report.Math.selectCopy(block, "loop_tail")
			}
		}
		first.tail = t
		p.Report.LoopTails = append(p.Report.LoopTails, first.ops[0].pc)
		p.Report.TailRegions += len(t.blocks)
		p.Report.TailInstructions += t.size
	}
}

type tailLive struct {
	flags flagSet
	latch bool
}

// The guarded continuation always runs its entire first region. Stop
// looking for kills at any observer. Only discard register writes when
// the continuation overwrites the register before a possible read.
func (r *region) tailInputs() (tailLive, uint16) {
	var used, killed flagSet
	var read, overwritten uint16
	needLatch := true
	for _, o := range r.ops {
		// A static branch captures its decision before the slot, which
		// always runs. Other transfers and raw multiplications have
		// implicit register effects.
		branch := o.op >= 5 && o.op <= 15
		if (o.control() && !branch) || !o.tailSafe() || o.op == 0x9f {
			break
		}
		uses, defs := o.flags()
		used |= uses
		killed |= defs & o.live &^ used
		if o.touchesRAM() {
			if o.op == 0x90 {
				break
			}
			needLatch = false
		}
		// Conservative for arithmetic: both possible input registers.
		// Selectors only affect their resolved consumer. Immediate loads
		// do not read the destination and LDW/LDB read just the index.
		op, n := o.op, o.op&15
		switch {
		case branch || op == 1 || op == 2 || op >= 0x10 && op <= 0x1f && !o.with ||
			op >= 0x20 && op <= 0x2f || op >= 0x3d && op <= 0x3f ||
			op >= 0xb0 && op <= 0xbf && !o.with:
		case op >= 0xa0 && op <= 0xaf || op >= 0xf0:
			if o.alt == 2 {
				read |= 1 << n
			}
		case op >= 0x40 && op <= 0x4b:
			read |= 1 << n
		case op == 0x70:
			read |= 1<<7 | 1<<8 // MERGE always consumes both high bytes
		default:
			read |= 1<<o.src | 1<<n
		}
		overwritten |= o.registerWrites() &^ read
	}
	return tailLive{flagAll &^ killed, needLatch}, overwritten
}

// Compute live flags and the unmasked RAM address backwards over both
// arms. Liveness is a union at each fork. SBK may need the incoming
// address even after its source index has changed. Keep existing word
// pairs and all physical memory effects in the original order.
func (t *loopTail) plan(head *region) {
	exit, killed := head.tailInputs()
	var implicit uint16
	for _, r := range t.blocks {
		for _, o := range r.ops {
			t.locals |= o.registerWrites()
			if o.op == 0x9f && !o.q15 {
				// Native FMULT/LMULT helpers access R6/R4 directly.
				implicit |= 1<<4 | 1<<6
			}
		}
	}
	t.locals &^= implicit
	t.publish = t.locals &^ killed
	inputs := map[uint32]tailLive{}
	for i := len(t.blocks) - 1; i >= 0; i-- {
		live := exit
		if i != len(t.blocks)-1 {
			live = tailLive{}
			for _, e := range t.blocks[i].edges {
				s := inputs[e.target]
				live.flags |= s.flags
				live.latch = live.latch || s.latch
			}
		}
		block, in := t.blocks[i].loopBlock(t.locals, live, false)
		t.blocks[i] = block
		inputs[block.ops[0].pc] = in
	}
}

// Recompute liveness on a private copy. In a fixed-width ROM stream
// DEC/BNE is a proved counted edge, so the branch needs no flag read.
func (r region) loopBlock(locals uint16, live tailLive, stream bool) (*region, tailLive) {
	r.ops = append([]nativeOp(nil), r.ops...)
	directTest := false
	for j := len(r.ops) - 1; j >= 0; j-- {
		o := &r.ops[j]
		o.stream = stream
		o.localRead = locals
		o.localWrite = locals & o.registerWrites()
		o.beforeSlot, o.localTest, o.deferFlags = false, false, false
		uses, defs := o.flags()
		if stream && o.op == 8 {
			uses = 0
		} else if o.op >= 8 && o.op <= 11 && live.flags&flagSZ == 0 {
			directTest = true
		}
		o.live = live.flags & defs
		live.flags = live.flags&^defs | uses
		if o.touchesRAM() {
			// Singletons are now part of this larger group too.
			o.ram = o.access()
			o.ram.group = 1
			if o.op == 0x90 {
				if !o.ram.fixed {
					live.latch = true
				}
			} else {
				o.ram.publish = live.latch
				live.latch = false
			}
		}
	}
	if directTest {
		r.planBranchValue()
	}

	return &r, live
}

func (t *loopTail) emit(w io.Writer) {
	root := t.blocks[0].ops[0].pc
	label := func(pc uint32) string {
		return fmt.Sprintf("tail_%02x_%02x", root, pc)
	}
	fmt.Fprintf(w, "            if (left >= %d && g->r[12] != 1 && g->r[13] == 0x%04x) {\n", t.credit, uint16(t.head))
	for m := t.locals; m != 0; m &= m - 1 {
		n := bits.TrailingZeros16(m)
		fmt.Fprintf(w, "            uint16_t tmp%d = g->r[%d];\n", n, n)
	}
	if root == t.head {
		fmt.Fprintln(w, "            do {")
	}
	fmt.Fprintf(w, "            SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_LOOP_TAIL, 0);\n", root)
	for i, r := range t.blocks {
		pc := r.ops[0].pc
		if i > 0 {
			fmt.Fprintf(w, "        %s:\n", label(pc))
		}
		fmt.Fprintf(w, "            {\n            SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_REGION, %d);\n            left -= %d;\n", pc, r.count, r.count)
		f := r.prefetch()
		for j, o := range r.ops {
			if o.op == 0x3c {
				fmt.Fprintln(w, "            --g->r[12];")
				if o.live&flagSZ != 0 {
					fmt.Fprintln(w, "            fx_sz(g, g->r[12]);")
				}
				f.value = fmt.Sprintf("0x%04x", uint16(t.head))
				continue
			}
			r.emitOperation(w, j, f.value)
		}
		if i+1 < len(t.blocks) {
			if len(r.edges) == 2 {
				fmt.Fprintf(w, "            if (taken) goto %s;\n            goto %s;\n", label(f.taken), label(f.fall))
			} else {
				fmt.Fprintf(w, "            goto %s;\n", label(r.edges[0].target))
			}
		}
		fmt.Fprintln(w, "            }")
	}
	if root == t.head {
		fmt.Fprintf(w, "            } while (left >= %d && g->r[12] != 1);\n", t.credit)
	}
	for m := t.publish; m != 0; m &= m - 1 {
		n := bits.TrailingZeros16(m)
		fmt.Fprintf(w, "            g->r[%d] = tmp%d;\n", n, n)
	}
	fmt.Fprintf(w, "            goto block_%02x;\n            }\n", t.head)
}
