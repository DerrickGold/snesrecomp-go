package promote

import (
	"math/rand"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func (n num) holds(v uint32) bool {
	return v >= n.min && v <= n.max && v&(1<<n.bits-1) == n.rem && !(n.gap.on() && v >= n.gap.lo && v <= n.gap.hi)
}

// around builds a bound that contains v.
func around(r *rand.Rand, v uint32, width int) num {
	m := mask(width)
	n := num{min: v - min(v, uint32(r.Intn(40))), max: min(m, v+uint32(r.Intn(40))), bits: uint8(r.Intn(congruence + 1))}
	if r.Intn(4) == 0 {
		n.min = 0
	}
	if r.Intn(4) == 0 {
		n.max = m
	}
	if r.Intn(5) == 0 {
		return exactly(v)
	}
	n.rem = v & (1<<n.bits - 1)
	if r.Intn(2) == 0 { // on either side of the value
		g := gap{lo: v + 1 + uint32(r.Intn(60))}
		if g.hi = g.lo + uint32(r.Intn(0x2200)); r.Intn(2) == 0 && v > 1 {
			g.hi = v - 1 - uint32(r.Intn(int(min(v-1, 60))))
			g.lo = g.hi - uint32(r.Intn(int(min(g.hi, 0x2200))+1))
		}
		if g.hi <= m && g.on() {
			n.gap = g
		}
	}
	return n.settled()
}

// Every fact must still describe the value the guest really computes. A bound
// that is too tight would turn a checked access into an unchecked one.
func TestNumberFactsStaySound(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	edge := []uint32{0, 1, 2, 0x7f, 0x80, 0xfe, 0xff, 0x100, 0x7fff, 0x8000, 0xfffe, 0xffff}
	for i := 0; i < 400000; i++ {
		width := 1 + r.Intn(2)
		m := mask(width)
		pick := func() uint32 {
			if r.Intn(3) == 0 {
				return edge[r.Intn(len(edge))] & m
			}
			return uint32(r.Intn(0x10000)) & m
		}
		v, w := pick(), pick()
		a, b := around(r, v, width), around(r, w, width)
		check := func(name string, n num, got uint32) {
			if !n.holds(got) {
				t.Fatalf("%s at width %d: %+v does not hold %#x (v=%#x in %+v, w=%#x in %+v)", name, width, n, got, v, a, w, b)
			}
		}
		check("join left", a.join(b), v)
		check("join right", a.join(b), w)
		delta := r.Intn(17) - 8
		check("add", a.add(delta, width), (v+uint32(delta))&m)
		check("and", a.and(w), v&w)
		check("shl", a.shl(width), v<<1&m)
		check("shr", a.shr(), v>>1)
		check("low", a.low(), v&0xff)
		for _, carry := range []int8{-1, 0, 1} {
			in := uint32(carry)
			if carry < 0 {
				in = uint32(r.Intn(2))
			}
			check("sum", sum(a, b, carry, width), (v+w+in)&m)
		}
		if lo, hi := min(v, w), max(v, w); lo <= v && v <= hi {
			check("clamp", a.clamp(lo, hi), v)
		}
	}
}

// Width changes keep both halves of the accumulator.
func TestAccumulatorFactsSurviveWidthChanges(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	for i := 0; i < 100000; i++ {
		v := uint32(r.Intn(0x10000))
		f := facts{a: around(r, v, 2)}
		f.setM(0, 1)
		if !f.lo.holds(v&0xff) || !f.hi.holds(v>>8) {
			t.Fatalf("split of %#x gave %+v and %+v", v, f.lo, f.hi)
		}
		f.setM(1, 0)
		if !f.a.holds(v) {
			t.Fatalf("rejoining %#x gave %+v", v, f.a)
		}
	}
}

// A branch proves something about the register behind it, on both sides.
func TestBranchesRefineTheTestedRegister(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	for i := 0; i < 200000; i++ {
		x := uint8(r.Intn(2))
		width := 2 - int(x)
		m := mask(width)
		v, bound := uint32(r.Intn(0x10000))&m, uint32(r.Intn(0x10000))&m
		if r.Intn(2) == 0 {
			bound = (v + uint32(r.Intn(5)) - 2) & m
		}
		before := around(r, v, width)
		f := facts{x: before, test: ir.X, bound: bound, compare: true}
		c, z := 0, 0
		if v >= bound {
			c = 1
		}
		if v == bound {
			z = 1
		}
		for _, flag := range []struct {
			reg ir.Reg
			v   int
		}{{ir.C, c}, {ir.ZF, z}} {
			g := f
			g.refine(flag.reg, flag.v, 0, x)
			if !g.x.holds(v) {
				t.Fatalf("%s=%d against %#x lost %#x: %+v became %+v", flag.reg, flag.v, bound, v, before, g.x)
			}
		}
		// DEX; BPL and DEX; BNE.
		after := (v - 1) & m
		g := facts{x: before.add(-1, width), test: ir.X, dec: true, decFrom: before}
		n := int(after >> (8*width - 1))
		h := g
		h.refine(ir.N, n, 0, x)
		if !h.x.holds(after) {
			t.Fatalf("N=%d after decrementing %#x lost it: %+v became %+v", n, v, before, h.x)
		}
		z = 0
		if after == 0 {
			z = 1
		}
		h = g
		h.refine(ir.ZF, z, 0, x)
		if !h.x.holds(after) {
			t.Fatalf("Z=%d after decrementing %#x lost it: %+v became %+v", z, v, before, h.x)
		}
	}
}
