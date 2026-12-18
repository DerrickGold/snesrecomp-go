package gsu

import (
	"fmt"
	"io"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/graph"
)

type cycleEntry struct {
	owner uint32
	index int
}

type loopComponent struct {
	heads  []uint32
	window bool
	inputs uint16
}

// EnableLoopComponents separates the full-credit code from scalar restart
// paths. First find cycles on the directed graph. Then include their entire
// weak components: an incoming or outgoing C goto may carry unpublished
// state, so moving only the strongly connected core is unsafe.
func (p *Program) EnableLoopComponents() {
	if p.cycleEntries != nil {
		return
	}
	p.cycleEntries = make(map[uint32]cycleEntry)
	var heads []uint32
	index := make(map[uint32]int)
	for _, i := range p.code {
		if p.regions[i.pc] != nil {
			index[i.pc] = len(heads)
			heads = append(heads, i.pc)
		}
	}
	direct, both := make([][]int, len(heads)), make([][]int, len(heads))
	fixed := make([]bool, len(heads))
	for j, pc := range heads {
		r := p.regions[pc]
		link := func(target uint32) {
			k, ok := index[target]
			if !ok {
				fixed[j] = true
				return
			}
			direct[j] = append(direct[j], k)
			both[j] = append(both[j], k)
			both[k] = append(both[k], j)
		}
		for _, e := range r.edges {
			link(e.target)
		}
		for _, e := range r.joins {
			link(e.target)
		}
		// A span bridge has a label in the original case and a direct
		// jump to the next primary body. Keep both in the page.
		if r.plotResumeCount != 0 {
			fixed[j] = true
			link(r.end)
		}
		// Loop-tail and stream shortcuts only use edges in this graph.
		// Short slices have their own links, never into primary bodies.
	}
	cyclic := make([]bool, len(heads))
	for _, part := range graph.Components(direct) {
		if len(part) > 1 || slices.Contains(direct[part[0]], part[0]) {
			cyclic[part[0]] = true
		}
	}
	for _, part := range graph.Components(both) {
		if len(part) < 2 {
			continue
		}
		cycle, anchored := false, false
		for _, j := range part {
			cycle = cycle || cyclic[j]
			anchored = anchored || fixed[j]
		}
		if !cycle || anchored {
			continue
		}
		slices.Sort(part)
		owner := heads[part[0]]
		for k, j := range part {
			p.cycleEntries[heads[j]] = cycleEntry{owner, k}
		}
		p.Report.LoopComponents++
		p.Report.LoopComponentRegions += len(part)
	}
}

func emitWindow(w io.Writer) {
	fmt.Fprintln(w, "    uint8_t *ram_bank = fx_ram_bank(g);")
	fmt.Fprintln(w, "    const unsigned ram_mask = (uint16_t)(g->ram_size - 1u);")
	fmt.Fprintln(w, "    (void)ram_bank; (void)ram_mask;")
}

// A single dense entry switch is reached only on a new full-credit entry.
// All internal branches (including backedges) remain ordinary direct jumps.
// Read the final plan so forwarding can be turned on in either order.
func (p *Program) emitComponents(w io.Writer, code []instruction) []*loopComponent {
	if len(p.cycleEntries) == 0 {
		return nil
	}
	var all []*loopComponent
	byHead := make(map[uint32]*loopComponent)
	for _, i := range code {
		e, ok := p.cycleEntries[i.pc]
		if !ok {
			continue
		}
		c := byHead[e.owner]
		if c == nil {
			c = &loopComponent{}
			byHead[e.owner] = c
			all = append(all, c)
		}
		c.heads = append(c.heads, i.pc)
		r := p.regions[i.pc]
		c.window = c.window || r.usesRAMWindow()
		c.inputs |= r.inRegs
	}
	for _, c := range all {
		fmt.Fprintf(w, "static unsigned page_cycle_%06x(SrGsu *g, unsigned left, unsigned entry) {\n", c.heads[0])
		if c.window {
			emitWindow(w)
		}
		emitRegs(w, c.inputs, "    uint16_t edge_r%d;\n")
		fmt.Fprintln(w, "    switch (entry) {")
		for _, pc := range c.heads {
			fmt.Fprintf(w, "    case %d: { /* guest PC %06x */\n", p.cycleEntries[pc].index, pc)
			p.regions[pc].emitBody(w)
			fmt.Fprintln(w, "        }")
		}
		fmt.Fprint(w, "    default: missing(g); break;\n    }\n    return left;\n}\n")
	}
	return all
}
