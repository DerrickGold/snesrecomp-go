package gsu

import (
	"fmt"
	"io"
)

// A delayed branch can put an operand selector in its slot. At an exact
// target, specialize just the instructions up to the first point where
// both paths have consumed their selectors. The remaining body is shared
// with ordinary entries, including all its exit and budget checks.
type prefixLink struct {
	target uint32
	count  int
	head   []nativeOp
}

func (r *region) joinPrefix(target uint32, entry operands) (prefixLink, bool) {
	var l prefixLink
	if r == nil || r.division != nil {
		return l, false
	}
	for j, base := range r.ops {
		if j+1 == len(r.ops) || base.control() || base.slot || base.q15 ||
			base.hook || base.fillLoop || base.plotLoop || base.ram.group != 0 {
			break
		}
		// Keep grouped RAM declarations and their first access on the
		// same path. Prefixes can change a literal to a load or a store.
		o := base
		o.operands = entry
		if o.control() || o.changesROMBank() {
			break
		}
		after, ok := o.next()
		if !ok {
			break
		}
		// The selected operation can define a different set of flags.
		// Keep all results until both paths have converged.
		o.live = flagAll
		l.head = append(l.head, o)
		entry = after
		if entry == (operands{}) && r.ops[j+1].operands == entry {
			if r.joinAt != 0 && r.joinAt != j+1 {
				break
			}
			l.target, l.count = target, r.count
			r.joinAt = j + 1
			return l, true
		}
	}
	return prefixLink{}, false
}

func (p *Program) linkPrefixes() {
	for _, i := range p.code {
		r := p.regions[i.pc]
		if r == nil || !r.delayed || r.exit == (operands{}) {
			continue
		}
		branch := r.ops[len(r.ops)-2]
		if branch.op < 5 || branch.op >= 16 {
			continue
		}
		link := func(target uint32) {
			if p.group(target) != p.group(i.pc) {
				return
			}
			if l, ok := p.regions[target].joinPrefix(target, r.exit); ok {
				r.joins = append(r.joins, l)
				p.Report.PrefixEdges++
			}
		}
		target := advance(branch.pc, 2+int(int8(branch.literal)))
		link(target)
		if branch.op != 5 && r.end != target {
			link(r.end)
		}
	}
}

func (l prefixLink) emit(w io.Writer, used int, guard string) {
	fmt.Fprintf(w, "            if (%sleft >= %d) {\n", guard, used+l.count)
	fmt.Fprintf(w, "                left -= %d;\n", used)
	fmt.Fprintf(w, "                SR_GSU_ACCOUNT(g, 0x%06xu, SR_GSU_WORK_REGION, %d);\n", l.target, l.count)
	for _, o := range l.head {
		o.emit(w)
	}
	fmt.Fprintf(w, "                goto joined_%02x;\n            }\n", l.target)
}
