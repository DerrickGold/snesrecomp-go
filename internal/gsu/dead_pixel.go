package gsu

import "slices"

// registerReads over-approximates the registers an operation can read,
// including implicit operands. A missed read could hide a live value, so
// any form not listed reads both its source and its register field.
func (o nativeOp) registerReads() uint16 {
	op, n := o.op, o.op&15
	src, reg := uint16(1)<<o.src, uint16(1)<<n
	switch {
	case op == 0:
		return 0xffff // STOP publishes the whole register file
	case op == 1 || op >= 5 && op <= 15 || op >= 0x20 && op <= 0x2f || op >= 0x3d && op <= 0x3f:
		return 0 // NOP, branches on flags and selectors
	case op == 2 || op >= 0x91 && op <= 0x94:
		return 1 << 15
	case op >= 0x10 && op <= 0x1f:
		if o.with {
			return src
		}
		return 0
	case op >= 0x30 && op <= 0x3b:
		return src | reg
	case op == 0x3c:
		return 1<<12 | 1<<13
	case op >= 0x40 && op <= 0x4b:
		return reg
	case op == 0x4c:
		return 1<<1 | 1<<2
	case op == 0x70:
		return 1<<7 | 1<<8
	case op == 0x9f:
		return src | 1<<6
	case op >= 0xa0 && op <= 0xaf || op >= 0xf0:
		if o.alt == 2 {
			return reg // SMS and SM store the register
		}
		return 0 // IBT, IWT, LMS and LM only define it
	case op >= 0xb0 && op <= 0xbf:
		if o.with {
			return reg
		}
		return 0
	case op >= 0xd0 && op <= 0xde || op >= 0xe0 && op <= 0xee:
		return reg
	}
	return src | reg
}

// deadPixelRead reports an RPIX whose value nobody can observe. The region
// always runs to its end once entered, so a later unconditional write of
// the destination before any read, with S/Z already dead at this op, means
// neither result can reach an exit, a callback or a later instruction.
func (r *region) deadPixelRead(j int) bool {
	o := r.ops[j]
	if o.op != 0x4c || o.alt&1 == 0 || o.dst >= 14 || o.slot || o.hook ||
		o.live&flagSZ != 0 || o.deferFlags || o.beforeSlot {
		return false
	}
	if r.math != nil && r.math.actions[j].kind != 0 {
		return false
	}
	d := uint16(1) << o.dst
	for _, q := range r.ops[j+1:] {
		// A ROM reader can still see this register even if another
		// instruction has already replaced the pixel's S/Z flags.
		if q.ramBarrier() || q.hook || q.registerReads()&d != 0 {
			return false
		}
		if q.registerWrites()&d != 0 {
			return true
		}
	}
	return false
}

// EnableDeadPixelReads lowers each provably unread RPIX to the pixel cache
// flush alone. The flush keeps the ordering of pending plots against later
// RAM reads, and the instruction still retires in place: only the unused
// colour read and its S/Z update disappear. Prefix-link copies planned
// before this pass keep the full read. Plan after other specializations.
func (p *Program) EnableDeadPixelReads() {
	if p.Report.DeadPixelReads != nil {
		return
	}
	sites := []uint32{}
	for _, regions := range []map[uint32]*region{p.regions, p.slices} {
		for _, r := range regions {
			for j := range r.ops {
				if r.deadPixelRead(j) {
					r.ops[j].deadPixel = true
					sites = append(sites, r.ops[j].pc)
				}
			}
		}
	}
	slices.Sort(sites)
	p.Report.DeadPixelReads = slices.Compact(sites)
}
