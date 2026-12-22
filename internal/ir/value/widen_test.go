package value

import (
	"math/rand"
	"testing"
)

func TestWidenCoversBothAndSettles(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	random := func(m uint32) Bounds {
		n := Bounds{Min: uint32(r.Intn(int(m) + 1)), Bits: uint8(r.Intn(Congruence + 1))}
		n.Max = n.Min + uint32(r.Intn(int(m-n.Min)+1))
		n.Rem = n.Min & (1<<n.Bits - 1)
		if r.Intn(2) == 0 && n.Max-n.Min > 2 {
			n.Gap = Gap{n.Min + 1, n.Max - 1}
		}
		return n
	}
	for range 100000 {
		width := 1 + r.Intn(2)
		n, changes := random(Mask(width)), 0
		for range 20 {
			o := random(Mask(width))
			next := n.Widen(o, width)
			for _, v := range []uint32{n.Min, o.Min, o.Min + (o.Max-o.Min)/2, o.Max} {
				if (n.Contains(v) || o.Contains(v)) && !next.Contains(v) {
					t.Fatalf("%+v and %+v widened to %+v without %x", n, o, next, v)
				}
			}
			if next != n {
				changes++
			}
			n = next
		}
		// Both ends, each congruence bit and the gap can change once.
		if changes > Congruence+3 {
			t.Fatalf("still moving after %d changes", changes)
		}
	}
	loop := Bounds{Max: 9}
	if got := loop.Widen(Bounds{Min: 1, Max: 10}, 2); got != Below(2) {
		t.Errorf("an end that grows went to %+v", got)
	}
	if got := loop.Widen(Bounds{Min: 1, Max: 8}, 2); got != loop {
		t.Errorf("a settled loop changed to %+v", got)
	}
	if got := (Bounds{Min: 4, Max: 8, Rem: 4, Bits: 3, Gap: Gap{5, 7}}).Interval(); got != (Bounds{Min: 4, Max: 8}) {
		t.Errorf("%+v", got)
	}
}

func TestPossibleBytes(t *testing.T) {
	p := Possible(0x12ff)
	if p.Low() != 0xff || p.High() != 0x12 || p.Swap() != 0xff12 || p.Join(0x8000) != 0x92ff {
		t.Fatalf("%x %x %x", p.Low(), p.High(), p.Swap())
	}
	for v := range uint32(65536) {
		if v&^uint32(p) == 0 && !p.Bounds().Contains(v) {
			t.Fatalf("%x is outside %+v", v, p.Bounds())
		}
	}
	if AnyBits(1) != 0xff || AnyBits(2) != 0xffff {
		t.Fatal("wrong width")
	}
}
