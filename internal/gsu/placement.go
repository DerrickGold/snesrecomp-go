package gsu

// Rotation is an emission choice only. The ROM address, original fetch
// page and every register still carry the unmodified guest PC. A group
// spans at most 1024 consecutive addresses, hence the low ten bits remain
// unique for all local block, span and tail labels even across a wrap.
func (p *Program) dispatch(pc uint32) uint32 {
	return (pc + p.bias) >> p.shift()
}

// Only the native function boundary changes. Block labels in merged
// functions use full PCs, and every physical index entry remains valid.
func (p *Program) owner(slot uint32) uint32 {
	if paired, ok := p.owners[slot]; ok {
		return paired
	}
	return slot
}

func (p *Program) group(pc uint32) uint32 { return p.owner(p.dispatch(pc)) }

func indexedDispatch(groups int, span uint32) bool {
	return groups >= 4 && span <= 1024 && span <= uint32(groups)*16
}

// Merging sparse groups can cross the table density limit even if the
// number of slots stays constant. Do not trade a table lookup on every
// dispatch for a few more static edges. Check the emitted key range.
func (p *Program) dispatchSize(bias uint32) (int, uint32) {
	if len(p.code) == 0 {
		return 0, 0
	}
	first := (p.code[0].pc + bias) >> dispatchShift
	last := first
	groups := 1
	for _, i := range p.code[1:] {
		if slot := (i.pc + bias) >> dispatchShift; slot != last {
			last = slot
			groups++
		}
	}
	return groups, last - first + 1
}

func (p *Program) usesIndex(bias uint32) bool {
	return indexedDispatch(p.dispatchSize(bias))
}

// Score the four possible alignments on whole 256-byte guest pages.
// Favor keeping backward arcs local without trading away more direct
// links overall. A tie keeps the original alignment, which is free at
// dispatch. R13 is only a prediction here. Actual LOOP handoffs always
// verify the live register, regardless of the chosen grouping.
func (p *Program) placePages(heads map[uint32]bool) {
	const unit = 256
	const positions = (1 << dispatchShift) / unit
	var cuts, back [positions]int
	p.visitSuccessors(heads, func(from, to uint32) {
		if p.regions[to] == nil || from>>16 != to>>16 || from>>8 == to>>8 {
			return
		}
		for j := range cuts {
			d := uint32(j * unit)
			if (from+d)>>dispatchShift != (to+d)>>dispatchShift {
				cuts[j]++
				if to < from {
					back[j]++
				}
			}
		}
	})
	best := 0
	indexed := p.usesIndex(0)
	for j := 1; j < len(cuts); j++ {
		if indexed && !p.usesIndex(uint32(j*unit)) {
			continue
		}
		if cuts[j] <= cuts[0] && (back[j] < back[best] || back[j] == back[best] && cuts[j] < cuts[best]) {
			best = j
		}
	}
	p.bias = uint32(best * unit)
	p.Report.DispatchBias = p.bias
	groups, span := p.dispatchSize(p.bias)
	p.Report.DispatchGroups = groups
	if indexedDispatch(groups, span) {
		p.Report.DispatchSlots = span
	}
}
