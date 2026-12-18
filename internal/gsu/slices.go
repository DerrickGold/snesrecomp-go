package gsu

const sliceLimit = 8

// planSlices supplies small restartable pieces of long regions for short
// device grants. The full path keeps its cross-instruction flag and RAM
// optimizations. Replan each shorter path from original instructions so
// an observable slice end commits all flags, RAM latches and selectors.
// Each instruction belongs to at most one secondary piece.
func (p *Program) planSlices() {
	p.slices = make(map[uint32]*region)
	for start, head := range p.code {
		base := p.regions[head.pc]
		if base == nil || base.count <= sliceLimit || base.division != nil {
			continue
		}
		end := start + base.count
		var prev *region
		for j := start; j < end; {
			r := planRegion(p.code[j:min(j+sliceLimit, end)], nil)
			if r == nil || r.count < 2 {
				// A guest jump or a slice can also enter inside an operand
				// sequence. Only the ordinary linear-entry guard can prove
				// such an entry, never a link from a non-adjacent piece.
				prev = nil
				j++
				continue
			}
			pc := p.code[j].pc
			if pc == head.pc && r.count == base.count {
				break
			}
			r.planRAM(&Report{})
			p.slices[pc] = r
			p.Report.SliceRegions++
			if prev != nil && !prev.delayed && prev.end == pc &&
				prev.exit == (operands{}) && !prev.ops[len(prev.ops)-1].changesROMBank() &&
				p.group(prev.ops[0].pc) == p.group(pc) && !r.ops[0].plotLoop {
				r.linked = true
				prev.edges = []regionEdge{{target: pc, count: r.count}}
			}
			prev = r
			j += r.count
		}
	}
}
