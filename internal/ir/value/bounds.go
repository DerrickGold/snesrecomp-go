// Package value holds target-width integer facts shared by IR analyses.
package value

// Bounds bounds an unsigned guest value and records its low bits. The value is
// in [min, max] and congruent to rem modulo 1<<bits.
type Bounds struct {
	Min, Max uint32
	Rem      uint32
	Bits     uint8
	Gap      Gap
}

// Gap is a range the value is not in, with both ends. The zero value is none.
// A range that min and max exclude already is not kept, so that repeated joins
// settle.
type Gap struct{ Lo, Hi uint32 }

func (g Gap) On() bool          { return g.Hi != 0 }
func (g Gap) Within(o Gap) bool { return o.On() && g.Lo >= o.Lo && g.Hi <= o.Hi }

func (g Gap) Hull(o Gap) Gap {
	switch {
	case !g.On():
		return o
	case !o.On():
		return g
	}
	return Gap{min(g.Lo, o.Lo), max(g.Hi, o.Hi)}
}

// outside says that the bounds alone keep the value out of a range.
func (n Bounds) Outside(g Gap) bool { return n.Max < g.Lo || n.Min > g.Hi }

// avoids says that the value is not in a range.
func (n Bounds) Avoids(g Gap) bool { return n.Outside(g) || g.Within(n.Gap) }

func (n Bounds) Settled() Bounds {
	if n.Outside(n.Gap) {
		n.Gap = Gap{}
	}
	return n
}

const Congruence = 5 // track up to 32-byte strides

func Exactly(v uint32) Bounds {
	return Bounds{Min: v, Max: v, Rem: v & (1<<Congruence - 1), Bits: Congruence}
}
func Below(width int) Bounds {
	if width == 1 {
		return Bounds{Max: 0xff}
	}
	return Bounds{Max: 0xffff}
}

func (n Bounds) Known() bool { return n.Min == n.Max }
func (n Bounds) Even() bool  { return n.Bits > 0 && n.Rem&1 == 0 }

func Mask(width int) uint32 {
	if width == 1 {
		return 0xff
	}
	return 0xffff
}

func (n Bounds) Join(o Bounds) Bounds {
	r := Bounds{Min: min(n.Min, o.Min), Max: max(n.Max, o.Max), Bits: min(n.Bits, o.Bits)}
	a, b := n.Gap, o.Gap
	if !a.On() && n.Outside(b) {
		a = b
	}
	if !b.On() && o.Outside(a) {
		b = a
	}
	if both := (Gap{max(a.Lo, b.Lo), min(a.Hi, b.Hi)}); both.Lo <= both.Hi {
		r.Gap = both
	}
	for r.Bits > 0 && (n.Rem^o.Rem)&(1<<r.Bits-1) != 0 {
		r.Bits--
	}
	r.Rem = n.Rem & (1<<r.Bits - 1)
	return r.Settled()
}

// wrappedInterval keeps the endpoints when the entire interval wraps
// together. A partial wrap produces two disjoint intervals, so widen it.
func wrappedInterval(lo, hi int64, mask uint32) (uint32, uint32, bool) {
	if lo&^int64(mask) != hi&^int64(mask) {
		return 0, mask, false
	}
	return uint32(lo) & mask, uint32(hi) & mask, true
}

// Add is modular at the given width. Low bits survive even a split wrap.
func (n Bounds) Add(delta int, width int) Bounds {
	m := Mask(width)
	r := Bounds{Rem: (n.Rem + uint32(delta)) & (1<<n.Bits - 1), Bits: n.Bits, Max: m}
	lo, hi := int64(n.Min)+int64(delta), int64(n.Max)+int64(delta)
	r.Min, r.Max, _ = wrappedInterval(lo, hi, m)
	if lo, hi := int64(n.Gap.Lo)+int64(delta), int64(n.Gap.Hi)+int64(delta); n.Gap.On() && lo >= 0 && hi > 0 && hi <= int64(m) {
		r.Gap = Gap{uint32(lo), uint32(hi)}
	}
	return r.Settled()
}

func (n Bounds) And(v uint32) Bounds {
	r := Bounds{Max: min(n.Max, v)}
	for r.Bits < Congruence && (r.Bits < n.Bits || v>>r.Bits&1 == 0) {
		r.Bits++
	}
	r.Rem = n.Rem & v & (1<<r.Bits - 1)
	if n.Known() {
		return Exactly(n.Min & v)
	}
	return r
}

func (n Bounds) Shl(width int) Bounds {
	m := Mask(width)
	r := Bounds{Max: m &^ 1, Bits: min(n.Bits+1, Congruence)}
	r.Rem = n.Rem << 1 & (1<<r.Bits - 1)
	if lo, hi, ok := wrappedInterval(int64(n.Min)<<1, int64(n.Max)<<1, m); ok {
		r.Min, r.Max = lo, hi
	}
	return r
}

func (n Bounds) Shr() Bounds { return Bounds{Min: n.Min >> 1, Max: n.Max >> 1} }

// low narrows to a byte, for an index register losing its high half.
func (n Bounds) Low() Bounds {
	r := Bounds{Max: 0xff, Rem: n.Rem, Bits: n.Bits}
	if n.Max <= 0xff {
		r.Min, r.Max = n.Min, n.Max
	} else if n.Known() {
		return Exactly(n.Min & 0xff)
	}
	return r
}

// High is the upper byte of a word, for an accumulator that splits into B:A.
// Low bits of the word say nothing about it.
func (n Bounds) High() Bounds {
	if n.Max > 0xffff {
		return Below(1)
	}
	lo, hi := n.Min>>8, n.Max>>8
	if lo == hi {
		return Exactly(lo)
	}
	return Bounds{Min: lo, Max: hi}
}

// Word joins two independent bytes. The low byte alone decides congruence.
// A gap in either byte is not contiguous in the word, so it is dropped.
func Word(hi, lo Bounds) Bounds {
	if hi.Max > 0xff || lo.Max > 0xff {
		return Below(2)
	}
	if hi.Known() && lo.Known() {
		return Exactly(hi.Min<<8 | lo.Min)
	}
	return Bounds{Min: hi.Min<<8 | lo.Min, Max: hi.Max<<8 | lo.Max, Rem: lo.Rem, Bits: lo.Bits}
}

// clamp intersects with [lo, hi]. An empty result marks a dead edge, for
// which any fact is sound. Keep the caller's bounds well formed.
func (n Bounds) Clamp(lo, hi uint32) Bounds {
	step := uint32(1) << n.Bits
	if hi < n.Max {
		n.Max = hi
		for n.Bits > 0 && n.Max >= step && n.Max&(step-1) != n.Rem {
			n.Max--
		}
	}
	if lo > n.Min {
		n.Min = lo
	}
	if n.Min > n.Max {
		n.Min = n.Max
	}
	return n.Settled()
}

func (n Bounds) Contains(v uint32) bool {
	return v >= n.Min && v <= n.Max && v&(1<<n.Bits-1) == n.Rem && !(n.Gap.On() && v >= n.Gap.Lo && v <= n.Gap.Hi)
}

// Fits reports whether every possible access lies in [0,limit), without
// treating an overflowing sum as a small address.
func (n Bounds) Fits(base uint32, width int, limit uint32) bool {
	return width > 0 && uint64(base)+uint64(n.Max)+uint64(width) <= uint64(limit)
}

// Sum adds two unsigned intervals with a known carry or -1 for either
// carry. Only keep endpoints if both wrap the same number of times.
// An unknown carry destroys congruence even when the endpoints are tight.
func Sum(a, b Bounds, carry int8, width int) Bounds {
	m := Mask(width)
	if a.Max > m || b.Max > m || carry < -1 || carry > 1 {
		return Below(width)
	}
	lo, hi := uint32(0), uint32(1)
	r := Below(width)
	if carry >= 0 {
		lo, hi = uint32(carry), uint32(carry)
		r.Bits = min(a.Bits, b.Bits)
		r.Rem = (a.Rem + b.Rem + lo) & (1<<r.Bits - 1)
	}
	lo += a.Min + b.Min
	hi += a.Max + b.Max
	r.Min, r.Max, _ = wrappedInterval(int64(lo), int64(hi), m)
	return r
}
