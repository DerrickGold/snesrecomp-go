package promote

import (
	"math/rand"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Save, restore and replace the bases and the registers in any order and at
// any widths. The facts must describe a machine that really does it.
func TestStackFactsDescribeTheMachine(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	known := map[string]int{}
	for range 30000 {
		m, x := uint8(r.Intn(2)), uint8(r.Intn(2))
		pb := uint32(r.Intn(256))
		a, d, db := uint32(r.Intn(0x10000)), uint32(r.Intn(0x10000)), uint32(r.Intn(256))
		xy := [2]uint32{uint32(r.Intn(0x10000)) & mask(2-int(x)), uint32(r.Intn(0x10000)) & mask(2-int(x))}
		var stack []uint32
		f := facts{seen: true, carry: -1, db: base{baseConst, db}, d: base{baseConst, d}}
		f.widen(m, x)
		push := func(v uint32, width int) {
			if width == 2 {
				stack = append(stack, v>>8)
			}
			stack = append(stack, v&0xff)
		}
		pull := func(width int) (v uint32) {
			for _, b := range stack[len(stack)-width:] {
				v = v<<8 | b
			}
			stack = stack[:len(stack)-width]
			return v
		}
		set := func(reg ir.Reg, v uint32, width int) {
			switch {
			case reg == ir.X:
				xy[0] = v
			case reg == ir.Y:
				xy[1] = v
			case width == 1:
				a = a&0xff00 | v
			default:
				a = v
			}
		}
		get := func(reg ir.Reg, width int) uint32 {
			return map[ir.Reg]uint32{ir.A: a, ir.X: xy[0], ir.Y: xy[1]}[reg] & mask(width)
		}
		for range 14 {
			reg := []ir.Reg{ir.A, ir.X, ir.Y}[r.Intn(3)]
			w := ir.RegisterWidth(reg, m, x)
			var op ir.Op
			v := newValues()
			switch r.Intn(13) {
			case 0:
				value := uint32(r.Intn(0x10000)) & mask(w)
				v.num[1] = exactly(value)
				op = ir.WriteReg{Reg: reg, Src: ir.Value{ID: 1}}
				set(reg, value, w)
			case 1, 2:
				op = ir.PushReg{Reg: reg}
				push(get(reg, w), w)
			case 3:
				op = ir.PushReg{Reg: ir.DB}
				push(db, 1)
			case 4:
				op = ir.PushReg{Reg: ir.D}
				push(d, 2)
			case 5:
				op = ir.PushReg{Reg: ir.PB}
				push(pb, 1)
			case 6:
				op = ir.PushReg{Reg: ir.P}
				push(uint32(r.Intn(256)), 1) // what is in it is not known
			case 7:
				word := uint32(r.Intn(0x10000))
				op = ir.PushEffectiveAddress{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: word}}
				push(word, 2)
			case 8:
				if len(stack) < w {
					continue
				}
				op = ir.PullReg{Reg: reg}
				set(reg, pull(w), w)
			case 9:
				if len(stack) < 1 {
					continue
				}
				op = ir.PullReg{Reg: ir.DB}
				db = pull(1)
			case 10:
				if len(stack) < 2 {
					continue
				}
				op = ir.PullReg{Reg: ir.D}
				d = pull(2)
			case 11:
				set := r.Intn(2) == 0
				bits := byte(0x10 << r.Intn(2))
				if op = ir.Op(ir.RepFlags{Mask: bits}); set {
					op = ir.SepFlags{Mask: bits}
					if bits == 0x10 {
						xy[0], xy[1] = xy[0]&0xff, xy[1]&0xff
					}
				}
			case 12:
				// A store can hit the stack, so nothing pushed is known now.
				op = ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank}, Width: 1}
				for i := range stack {
					stack[i] ^= uint32(r.Intn(2))
				}
			}
			m, x = f.step(op, v, m, x, pb)
			if f.depth != len(stack) {
				t.Fatalf("%T%+v: %d bytes deep and not %d", op, op, len(stack), f.depth)
			}
			for i, n := range f.pushed {
				if at := len(stack) - len(f.pushed) + i; at < 0 || !n.Contains(stack[at]) {
					t.Fatalf("%T%+v: %x is not %+v", op, op, stack, f.pushed)
				}
			}
			if f.db.kind == baseConst && f.db.c != db || f.d.kind == baseConst && f.d.c != d {
				t.Fatalf("%T%+v: DB=%02x D=%04x are not %+v %+v", op, op, db, d, f.db, f.d)
			}
			if m == 0 && !f.a.Contains(a) || m != 0 && !(f.lo.Contains(a&0xff) && f.hi.Contains(a>>8)) || !f.x.Contains(xy[0]) || !f.y.Contains(xy[1]) {
				t.Fatalf("%T%+v at %d%d: A=%04x X=%04x Y=%04x", op, op, m, x, a, xy[0], xy[1])
			}
			for _, long := range []bool{false, true} {
				to, ok := f.returnTo(pb, long)
				if !ok {
					continue
				}
				n, bank := len(stack), pb
				if long {
					bank = stack[n-3]
				}
				if want := bank<<16 | (stack[n-2]<<8|stack[n-1]+1)&0xffff; stack[n-1] != 0xff && to != want {
					t.Fatalf("returns to %06x and not %06x", to, want)
				}
				known["return"]++
			}
			if f.db.kind == baseConst {
				known["DB"]++
			}
			if f.restored {
				known["restored D"]++
			}
		}
	}
	for _, what := range []string{"return", "DB", "restored D"} {
		if known[what] == 0 {
			t.Errorf("never knew anything about %s", what)
		}
	}
}

func TestPushedAddressesAtJoins(t *testing.T) {
	path := func(word uint32, extra int) facts {
		f := facts{seen: true, carry: -1}
		f.widen(0, 0)
		f.push(exactly(word), 2)
		for range extra {
			f.push(exactly(1), 1)
		}
		return f
	}
	if to, ok := path(0xffff, 0).join(path(0xffff, 0)).pushedTarget(0x12); !ok || to != 0x120000 {
		t.Fatalf("%06x %v", to, ok) // the increment stays in the bank
	}
	for _, other := range []facts{path(0x80ff, 0), path(0x8100, 0), path(0x8000, 1)} {
		if to, ok := path(0x8000, 0).join(other).pushedTarget(0); ok {
			t.Fatalf("made up a return to %06x", to)
		}
	}
	// What a joined path pushes must not show up in the other one.
	f := path(0x8000, 0)
	g, h := f, f
	g.push(exactly(1), 1)
	h.push(exactly(2), 1)
	if n := g.pull(1); n != exactly(1) {
		t.Fatalf("%+v", n)
	}
	// A new S leaves the known bytes behind.
	f.transfer(ir.Transfer{Source: ir.X, Destination: ir.S}, 0, 0)
	if _, ok := f.returnTo(0, false); ok || !f.free {
		t.Fatal("kept the old stack behind TXS")
	}
}

func (f facts) pushedTarget(bank uint32) (uint32, bool) { return f.returnTo(bank, false) }

// The bytes below and above a routine's frame count for its entry check, at
// the widths each instruction runs with.
func TestSummaryCountsStackTraffic(t *testing.T) {
	long, short := uint32(0x028000), uint32(0x8000)
	pc := uint32(0x018010)
	for _, c := range []struct {
		name  string
		m, x  uint8
		ops   []ir.Op
		low   int
		above int
		db, d bool
	}{
		{"PHA at 8 bits", 1, 0, []ir.Op{ir.PushReg{Reg: ir.A}}, 1, 0, false, false},
		{"PHX PHA", 1, 0, []ir.Op{ir.PushReg{Reg: ir.X}, ir.PushReg{Reg: ir.A}}, 3, 0, false, false},
		{"PLA above", 0, 1, []ir.Op{ir.PullReg{Reg: ir.A}}, 0, 2, false, false},
		{"PLX above at 8 bits", 0, 1, []ir.Op{ir.PullReg{Reg: ir.X}}, 0, 1, false, false},
		{"PHD PLD", 1, 1, []ir.Op{ir.PushReg{Reg: ir.D}, ir.PullReg{Reg: ir.D}}, 2, 0, false, true},
		{"PHK PLB", 1, 1, []ir.Op{ir.PushReg{Reg: ir.PB}, ir.PullReg{Reg: ir.DB}}, 1, 0, true, false},
		{"TCD", 1, 1, []ir.Op{ir.Transfer{Source: ir.A, Destination: ir.D}}, 0, 0, false, true},
		{"JSR", 0, 0, []ir.Op{ir.PushReg{Reg: ir.A}, ir.Call{Target: &short, SourcePC: &pc}}, 4, 0, false, false},
		{"JSL", 0, 0, []ir.Op{ir.PushReg{Reg: ir.A}, ir.Call{Target: &long, Long: true, SourcePC: &pc}}, 5, 0, false, false},
	} {
		b := Block{M: c.m, X: c.x}
		for _, op := range c.ops {
			b.Code = append(b.Code, Instr{PC: pc, M: c.m, X: c.x, Ops: []ir.Op{op}})
		}
		r := &routine{Unit: &Unit{Key: ir.HandlerKey{Address: 0x018000, M: c.m, X: c.x}, Blocks: []Block{b}},
			in: []facts{{seen: true, carry: -1}}, stop: []string{""}, leaves: make([]leave, 1), tails: make([][]tail, 1),
			calls: make([]call, 1), host: make([]hostReach, 1), guards: make([]guards, 1), checks: make([]check, 1), objects: make([]state, 1)}
		r.in[0].widen(c.m, c.x)
		if op, ok := c.ops[len(c.ops)-1].(ir.Call); ok {
			r.calls[0] = call{kind: callOrdinary, op: &op}
		}
		r.summarize()
		if r.low != c.low || r.above != c.above || r.writesDB != c.db || r.writesD != c.d {
			t.Errorf("%s: %d below, %d above, DB %v, D %v", c.name, r.low, r.above, r.writesDB, r.writesD)
		}
	}
}

// The guest clears B with LDA #0, XBA and then indexes with a byte it loads:
// LDA dp,X / TAX with a wide X. X is that byte, extended by the zero in B. An
// access behind it cannot carry into the registers of the next bank, which an
// unknown X could, so it needs no index test. Any other B is still unknown.
func TestByteIndexUnderAClearedHighByte(t *testing.T) {
	x := ir.X
	table := ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0xc984, Index: &x}
	const m = 1
	run := func(clear bool) facts {
		f := facts{seen: true, carry: -1}
		f.widen(m, 0)
		step := func(ops ...ir.Op) {
			v := newValues()
			for _, op := range ops {
				f.step(op, v, m, 0, 0xc1)
			}
		}
		if clear {
			step(ir.ConstI{Width: 1, Out: ir.Value{ID: 1}}, ir.WriteReg{Reg: ir.A, Src: ir.Value{ID: 1}})
			step(ir.ExchangeAccumulatorBytes{})
		}
		step(ir.Read{Seg: ir.SegRef{Kind: ir.Direct, Offset: 0xb6, Index: &x}, Width: 1, Out: ir.Value{ID: 2}}, ir.WriteReg{Reg: ir.A, Src: ir.Value{ID: 2}})
		step(ir.Transfer{Source: ir.A, Destination: ir.X})
		return f
	}
	reaches := func(f facts) bool {
		first, last, paged, known := f.extent(table, 2)
		return !known || meets(first, last, paged, use{reads: true}.registers())
	}
	f := run(true)
	if f.x.Min != 0 || f.x.Max != 0xff || reaches(f) {
		t.Fatalf("X is %+v behind a cleared B", f.x)
	}
	// Every byte the load can deliver, on a machine with B clear.
	for low := range uint32(256) {
		if got := 0x00<<8 | low; !f.x.Contains(got) {
			t.Fatalf("X=%04x is outside %+v", got, f.x)
		}
	}
	if f := run(false); f.x.Max != 0xffff || !reaches(f) {
		t.Fatalf("X is %+v without knowing B", f.x)
	}
}

// What a promoted body cannot contain, and where a block has to end.
func TestPromotionRejectsWhatItCannotWrite(t *testing.T) {
	for _, c := range []struct {
		op   ir.Op
		x    uint8
		want bool
	}{
		{ir.BlockMove{}, 0, true},
		{ir.BlockMove{}, 1, false}, // the move helper takes word indexes only
		{ir.ShiftRun{Kind: ir.LSR, Width: 2, Count: 2}, 0, false},
		{ir.ReadParameter{}, 0, false},
		{ir.WriteReg{Reg: ir.A}, 0, true},
		{ir.WriteReg{Reg: ir.A, Width: 1}, 0, false}, // the writer assigns at the live width
		{ir.SetFlag{Flag: ir.M}, 0, false},
		{ir.PullReg{Reg: ir.PB}, 0, false},
	} {
		if _, _, ok := effects(c.op, 0, c.x); ok != c.want {
			t.Errorf("%T%+v at X=%d: %v", c.op, c.op, c.x, ok)
		}
	}
	block := func(ops ...ir.Op) *Block { return &Block{Code: []Instr{{Ops: []ir.Op{ir.Nop{}}}, {Ops: ops}}} }
	for _, c := range []struct {
		b    *Block
		want bool
	}{
		{block(ir.Transfer{Source: ir.X, Destination: ir.S}), true},
		{block(ir.Transfer{Source: ir.A, Destination: ir.S}), true},
		{block(ir.Transfer{Source: ir.S, Destination: ir.X}), false},
		{block(ir.Transfer{Source: ir.A, Destination: ir.D}), false},
		{block(ir.PushReg{Reg: ir.A}), false},
		{&Block{}, false},
	} {
		if got := c.b.movesStack(); got != c.want {
			t.Errorf("%+v moves S: %v", c.b.Code, got)
		}
	}
}
