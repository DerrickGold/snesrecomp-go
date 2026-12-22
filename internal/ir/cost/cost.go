// Package cost ranks legal IR alternatives. It does not establish legality.
// Within one choice, costs and savings must use the same relative units.
// Do not add guest instruction counts to linked bytes or profile hits.
package cost

import (
	"cmp"
	"math/bits"
)

// Estimate charges Setup and Retry once per evaluation, and Extra once
// for the generated body (four code units per work unit). Counts come
// from bounded compiler inventories, never unbounded profile counters.
type Estimate struct {
	Saved, Setup, Extra, Retry int
}

func (e Estimate) Net(uses int) int {
	return uses*(e.Saved-e.Setup-e.Retry) - (e.Extra+3)/4
}

// Shared compares inlining at each distinct site against one body.
// Body is already expressed in work units.
func Shared(sites, inline, call, body int) int {
	return Estimate{Saved: inline, Setup: call, Extra: 4 * body}.Net(sites)
}

// Density orders larger benefits per unit of growth first. Compare the
// full products even when a hit counter occupies all 64 bits. A useful
// zero-growth choice wins, and zero benefit always ranks last.
func Density(a, sizeA, b, sizeB uint64) int {
	if a == 0 || b == 0 {
		return cmp.Compare(b, a)
	}
	hiA, loA := bits.Mul64(a, sizeB)
	hiB, loB := bits.Mul64(b, sizeA)
	return cmp.Or(cmp.Compare(hiB, hiA), cmp.Compare(loB, loA))
}

// WeightedWork uses fractional execution estimates for promotion. The
// static footprint counts an instruction once across all executions.
type WeightedWork struct {
	Work float64
	Size int
}

func (w *WeightedWork) Add(count int, runs float64) {
	w.Work += float64(count) * runs
	w.Size += count
}
func (w WeightedWork) Density() float64 {
	if w.Size == 0 {
		return 0
	}
	return w.Work / float64(w.Size)
}

// Budget is in the resource units of its caller. Required choices may
// overdraw it. A declined choice never consumes space.
type Budget int

func (b *Budget) Reserve(size int, required bool) bool {
	if size < 0 || !required && size > int(*b) {
		return false
	}
	*b -= Budget(size)
	return true
}
