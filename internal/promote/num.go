package promote

// num bounds an unsigned guest value and records its low bits. The value is
// in [min, max] and congruent to rem modulo 1<<bits.
type num struct {
	min, max uint32
	rem      uint32
	bits     uint8
	gap      gap
}

// gap is a range the value is not in, with both ends. The zero value is none.
// A range that min and max exclude already is not kept, so that repeated joins
// settle.
type gap struct{ lo, hi uint32 }

func (g gap) on() bool          { return g.hi != 0 }
func (g gap) within(o gap) bool { return o.on() && g.lo >= o.lo && g.hi <= o.hi }

func (g gap) hull(o gap) gap {
	switch {
	case !g.on():
		return o
	case !o.on():
		return g
	}
	return gap{min(g.lo, o.lo), max(g.hi, o.hi)}
}

// outside says that the bounds alone keep the value out of a range.
func (n num) outside(g gap) bool { return n.max < g.lo || n.min > g.hi }

// avoids says that the value is not in a range.
func (n num) avoids(g gap) bool { return n.outside(g) || g.within(n.gap) }

func (n num) settled() num {
	if n.outside(n.gap) {
		n.gap = gap{}
	}
	return n
}

const congruence = 5 // track up to 32-byte strides

func exactly(v uint32) num {
	return num{min: v, max: v, rem: v & (1<<congruence - 1), bits: congruence}
}
func below(width int) num {
	if width == 1 {
		return num{max: 0xff}
	}
	return num{max: 0xffff}
}

func (n num) known() bool { return n.min == n.max }
func (n num) even() bool  { return n.bits > 0 && n.rem&1 == 0 }

func mask(width int) uint32 {
	if width == 1 {
		return 0xff
	}
	return 0xffff
}

func (n num) join(o num) num {
	r := num{min: min(n.min, o.min), max: max(n.max, o.max), bits: min(n.bits, o.bits)}
	a, b := n.gap, o.gap
	if !a.on() && n.outside(b) {
		a = b
	}
	if !b.on() && o.outside(a) {
		b = a
	}
	if both := (gap{max(a.lo, b.lo), min(a.hi, b.hi)}); both.lo <= both.hi {
		r.gap = both
	}
	for r.bits > 0 && (n.rem^o.rem)&(1<<r.bits-1) != 0 {
		r.bits--
	}
	r.rem = n.rem & (1<<r.bits - 1)
	return r.settled()
}

// add is modular at the given width. Low bits survive a wrap, bounds do not.
func (n num) add(delta int, width int) num {
	m := mask(width)
	r := num{rem: (n.rem + uint32(delta)) & (1<<n.bits - 1), bits: n.bits, max: m}
	lo, hi := int64(n.min)+int64(delta), int64(n.max)+int64(delta)
	if lo >= 0 && hi <= int64(m) {
		r.min, r.max = uint32(lo), uint32(hi)
	}
	if lo, hi := int64(n.gap.lo)+int64(delta), int64(n.gap.hi)+int64(delta); n.gap.on() && lo >= 0 && hi > 0 && hi <= int64(m) {
		r.gap = gap{uint32(lo), uint32(hi)}
	}
	return r.settled()
}

func (n num) and(v uint32) num {
	r := num{max: min(n.max, v)}
	for r.bits < congruence && (r.bits < n.bits || v>>r.bits&1 == 0) {
		r.bits++
	}
	r.rem = n.rem & v & (1<<r.bits - 1)
	if n.known() {
		return exactly(n.min & v)
	}
	return r
}

func (n num) shl(width int) num {
	m := mask(width)
	r := num{max: m &^ 1, bits: min(n.bits+1, congruence)}
	r.rem = n.rem << 1 & (1<<r.bits - 1)
	if n.max<<1 <= m {
		r.min, r.max = n.min<<1, n.max<<1
	}
	return r
}

func (n num) shr() num { return num{min: n.min >> 1, max: n.max >> 1} }

// low narrows to a byte, for an index register losing its high half.
func (n num) low() num {
	r := num{max: 0xff, rem: n.rem, bits: n.bits}
	if n.max <= 0xff {
		r.min, r.max = n.min, n.max
	} else if n.known() {
		return exactly(n.min & 0xff)
	}
	return r
}

// clamp intersects with [lo, hi]. An empty result marks a dead edge, for
// which any fact is sound. Keep the caller's bounds well formed.
func (n num) clamp(lo, hi uint32) num {
	step := uint32(1) << n.bits
	if hi < n.max {
		n.max = hi
		for n.bits > 0 && n.max >= step && n.max&(step-1) != n.rem {
			n.max--
		}
	}
	if lo > n.min {
		n.min = lo
	}
	if n.min > n.max {
		n.min = n.max
	}
	return n.settled()
}
