package promote

import (
	"math/rand"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// around builds a bound that contains v.
func around(r *rand.Rand, v uint32, width int) num {
	m := mask(width)
	n := num{Min: v - min(v, uint32(r.Intn(40))), Max: min(m, v+uint32(r.Intn(40))), Bits: uint8(r.Intn(congruence + 1))}
	if r.Intn(4) == 0 {
		n.Min = 0
	}
	if r.Intn(4) == 0 {
		n.Max = m
	}
	if r.Intn(5) == 0 {
		return exactly(v)
	}
	n.Rem = v & (1<<n.Bits - 1)
	if r.Intn(2) == 0 { // on either side of the value
		g := gap{Lo: v + 1 + uint32(r.Intn(60))}
		if g.Hi = g.Lo + uint32(r.Intn(0x2200)); r.Intn(2) == 0 && v > 1 {
			g.Hi = v - 1 - uint32(r.Intn(int(min(v-1, 60))))
			g.Lo = g.Hi - uint32(r.Intn(int(min(g.Hi, 0x2200))+1))
		}
		if g.Hi <= m && g.On() {
			n.Gap = g
		}
	}
	return n.Settled()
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
			if !n.Contains(got) {
				t.Fatalf("%s at width %d: %+v does not hold %#x (v=%#x in %+v, w=%#x in %+v)", name, width, n, got, v, a, w, b)
			}
		}
		check("join left", a.Join(b), v)
		check("join right", a.Join(b), w)
		delta := r.Intn(17) - 8
		check("add", a.Add(delta, width), (v+uint32(delta))&m)
		check("and", a.And(w), v&w)
		check("and bounds", ir.ArithmeticBounds(ir.And, width, a, b, -1, false), v&w)
		check("xor bounds", ir.ArithmeticBounds(ir.Xor, width, a, b, -1, false), v^w)
		check("shl", a.Shl(width), v<<1&m)
		check("shr", a.Shr(), v>>1)
		check("low", a.Low(), v&0xff)
		for _, carry := range []int8{-1, 0, 1} {
			in := uint32(carry)
			if carry < 0 {
				in = uint32(r.Intn(2))
			}
			check("sum", ir.ArithmeticBounds(ir.Add, width, a, b, carry, false), (v+w+in)&m)
			check("subtract", ir.ArithmeticBounds(ir.Sub, width, a, b, carry, false), (v-w-1+in)&m)
		}
		if lo, hi := min(v, w), max(v, w); lo <= v && v <= hi {
			check("clamp", a.Clamp(lo, hi), v)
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
		if !f.lo.Contains(v&0xff) || !f.hi.Contains(v>>8) {
			t.Fatalf("split of %#x gave %+v and %+v", v, f.lo, f.hi)
		}
		f.setM(1, 0)
		if !f.a.Contains(v) {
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
		f := facts{x: before, flags: ir.CompareSource(ir.X, width, bound)}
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
			g.refine(flag.reg, flag.v == 1, 0, x)
			if !g.x.Contains(v) {
				t.Fatalf("%s=%d against %#x lost %#x: %+v became %+v", flag.reg, flag.v, bound, v, before, g.x)
			}
		}
		// DEX; BPL and DEX; BNE.
		after := (v - 1) & m
		g := facts{x: before}
		g.step(ir.IncReg{Reg: ir.X, Delta: -1}, newValues(), 0, x, 0)
		n := int(after >> (8*width - 1))
		h := g
		h.refine(ir.N, n == 1, 0, x)
		if !h.x.Contains(after) {
			t.Fatalf("N=%d after decrementing %#x lost it: %+v became %+v", n, v, before, h.x)
		}
		z = 0
		if after == 0 {
			z = 1
		}
		h = g
		h.refine(ir.ZF, z == 1, 0, x)
		if !h.x.Contains(after) {
			t.Fatalf("Z=%d after decrementing %#x lost it: %+v became %+v", z, v, before, h.x)
		}
	}
}

// A transfer or a partial write at any mix of widths, on facts that describe
// the registers before it, has to describe them after it as well.
func TestTransfersAndPartialWritesInEveryMode(t *testing.T) {
	r := rand.New(rand.NewSource(5))
	regs := []ir.Reg{ir.A, ir.X, ir.Y, ir.D, ir.S}
	for i := 0; i < 400000; i++ {
		m, x := uint8(r.Intn(2)), uint8(r.Intn(2))
		wx := 2 - int(x)
		a, d := uint32(r.Intn(0x10000)), uint32(r.Intn(0x10000))
		index := map[ir.Reg]uint32{ir.X: uint32(r.Intn(0x10000)) & mask(wx), ir.Y: uint32(r.Intn(0x10000)) & mask(wx)}
		f := facts{x: around(r, index[ir.X], wx), y: around(r, index[ir.Y], wx)}
		if m == 0 {
			f.a = around(r, a, 2)
		} else {
			f.lo, f.hi = around(r, a&0xff, 1), around(r, a>>8, 1)
		}
		if r.Intn(2) == 0 {
			f.d = base{baseConst, d}
		}
		set := func(reg ir.Reg, v uint32, width int) {
			switch {
			case reg == ir.A && width == 1:
				a = a&0xff00 | v&0xff
			case reg == ir.A:
				a = v
			case reg == ir.D:
				d = v
			case reg != ir.S:
				index[reg] = v & mask(width)
			}
		}
		live := func(reg ir.Reg) int { return ir.RegisterWidth(reg, m, x) }
		name := ""
		switch r.Intn(4) {
		case 0: // an 8-bit or 16-bit result in a temporary
			to := regs[r.Intn(3)]
			w := live(to)
			v := newValues()
			value := uint32(r.Intn(0x10000)) & mask(w)
			v.num[1] = around(r, value, w)
			f.step(ir.WriteReg{Reg: to, Src: ir.Value{ID: 1}}, v, m, x, 0)
			set(to, value, w)
			name = "write " + string(to)
		case 1:
			f.step(ir.ExchangeAccumulatorBytes{}, newValues(), m, x, 0)
			set(ir.A, a<<8&0xff00|a>>8, 2)
			name = "exchange"
		default:
			from, to := regs[r.Intn(5)], regs[r.Intn(4)]
			if from == to || from == ir.S && to == ir.D || (from == ir.X || from == ir.Y) && to == ir.D {
				continue
			}
			v := uint32(r.Intn(0x10000)) // S, about which nothing is known
			switch from {
			case ir.A:
				v = a
			case ir.X, ir.Y:
				v = index[from]
			case ir.D:
				v = d
			}
			w := 2
			if to != ir.D && !(to == ir.A && (from == ir.D || from == ir.S)) {
				w = live(to)
			}
			f.step(ir.Transfer{Source: from, Destination: to}, newValues(), m, x, 0)
			set(to, v, w)
			name = string(from) + " to " + string(to)
		}
		// Look at it through both widths of A.
		for range 2 {
			if m == 0 && !f.a.Contains(a) || m != 0 && (!f.lo.Contains(a&0xff) || !f.hi.Contains(a>>8)) {
				t.Fatalf("%s at %d%d: A=%04x outside %+v or %+v:%+v", name, m, x, a, f.a, f.hi, f.lo)
			}
			f.setM(m, 1-m)
			m = 1 - m
		}
		if !f.x.Contains(index[ir.X]) || !f.y.Contains(index[ir.Y]) {
			t.Fatalf("%s at %d%d: X=%04x Y=%04x outside %+v or %+v", name, m, x, index[ir.X], index[ir.Y], f.x, f.y)
		}
		if f.d.kind == baseConst && f.d.c != d || f.d.kind == baseLow && !lowPage(d) {
			t.Fatalf("%s at %d%d: D=%04x is not %+v", name, m, x, d, f.d)
		}
	}
}
