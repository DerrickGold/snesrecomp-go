package gsu

import (
	"fmt"
	"io"
)

// EnablePairedBranches selects the required credit with the same pre-slot
// decision as the transfer. Both paths must be ordinary direct edges at
// the same flag-publication point. Keep specialized bridges and mixed
// deferred/ordinary edges on the original paths.
func (p *Program) EnablePairedBranches() {
	for _, r := range p.regions {
		if r.pairedBranch || len(r.edges) != 2 || len(r.joins) != 0 {
			continue
		}
		f := r.prefetch()
		if f.dynamic || f.taken == f.fall {
			continue
		}
		a, b := r.edges[0], r.edges[1]
		if a.target != f.taken {
			a, b = b, a
		}
		if a.target != f.taken || b.target != f.fall ||
			a.bulk || b.bulk || a.plotBridge || b.plotBridge ||
			a.skipFlags != b.skipFlags || a.skipFlags != (r.late != 0) {
			continue
		}
		r.pairedBranch = true
		p.Report.PairedBranches++
	}
}

// Read the final edges at emission so either planning order composes
// with register forwarding. For a deferred pair this only replaces the
// first attempt. A shorter grant can still publish flags and use the
// ordinary direct edge when it covers the successor but not the kill.
func (r *region) emitPairedBranch(w io.Writer, f prefetchPlan) {
	taken, fall := r.edges[0], r.edges[1]
	if taken.target != f.taken {
		taken, fall = fall, taken
	}
	a, b := taken.count, fall.count
	if taken.skipFlags {
		a, b = taken.killCredit, fall.killCredit
	}
	fmt.Fprint(w, "            if (")
	if r.ops[len(r.ops)-1].changesROMBank() {
		fmt.Fprint(w, "g->rombr < 0x60 && ")
	}
	if x, y := r.evenCheck(taken.target), r.evenCheck(fall.target); x != "" || y != "" {
		fmt.Fprintf(w, "(taken ? %s1 : %s1) && ", x, y)
	}
	if a == b {
		fmt.Fprintf(w, "left >= %d", r.count+a)
	} else {
		fmt.Fprintf(w, "left >= (taken ? %d : %d)", r.count+a, r.count+b)
	}
	fmt.Fprintf(w, ") {\n                left -= %d;\n                if (taken) {\n", r.count)
	r.transfer(w, taken)
	fmt.Fprintln(w, "                }")
	r.transfer(w, fall)
	fmt.Fprintln(w, "            }")
}
