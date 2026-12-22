package ir

import (
	"math/rand"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

// guest is a small concrete machine for the scalar part of an operation.
// Values it reads from elsewhere (temporaries, memory, D, S) are inputs.
type guest struct {
	a, x, y    uint16
	n, z, c, v bool
}

type outside struct {
	src, rhs, word uint16
	decimal        bool
}

func (g *guest) fields(s FieldSet, from guest) {
	if s&FieldA != 0 {
		g.a = g.a&0xff00 | from.a&0xff
	}
	if s&FieldB != 0 {
		g.a = g.a&0xff | from.a&0xff00
	}
	if s&FieldX != 0 {
		g.x = from.x
	}
	if s&FieldY != 0 {
		g.y = from.y
	}
	for _, f := range []struct {
		bit     FieldSet
		to, src *bool
	}{{FieldN, &g.n, &from.n}, {FieldZ, &g.z, &from.z}, {FieldC, &g.c, &from.c}, {FieldV, &g.v, &from.v}} {
		if s&f.bit != 0 {
			*f.to = *f.src
		}
	}
}

func (g *guest) nz(v uint16, width int) {
	if width == 1 {
		v &= 0xff
	}
	g.z, g.n = v == 0, v>>(8*width-1)&1 != 0
}

func (g *guest) get(r Reg, width int) uint16 {
	v := map[Reg]uint16{A: g.a, X: g.x, Y: g.y}[r]
	if width == 1 {
		v &= 0xff
	}
	return v
}

// set follows the hardware: B survives a byte write, an index loses its top.
func (g *guest) set(r Reg, v uint16, width int) {
	switch {
	case r == A && width == 1:
		g.a = g.a&0xff00 | v&0xff
	case r == A:
		g.a = v
	default:
		if width == 1 {
			v &= 0xff
		}
		if r == X {
			g.x = v
		} else if r == Y {
			g.y = v
		}
	}
}

func (g *guest) flag(r Reg) *bool {
	return map[Reg]*bool{N: &g.n, ZF: &g.z, C: &g.c, V: &g.v}[r]
}

func truth(b bool) uint32 {
	if b {
		return 1
	}
	return 0
}

// run returns what the operation makes visible outside of these registers.
func (g *guest) run(t *testing.T, raw Op, m, x uint8, in outside) uint32 {
	live := func(r Reg) int {
		if r == A {
			return 2 - int(m)
		}
		return 2 - int(x)
	}
	index := func(s SegRef) uint32 {
		switch {
		case s.Kind == DPIndirectX:
			return uint32(g.x)
		case s.Kind == StackRelativeIndirectY:
			return uint32(g.y)
		case s.Index == nil:
			return 0
		}
		return uint32(g.get(*s.Index, 2))
	}
	width := func(w int, r Reg) int {
		if w == 0 {
			return live(r)
		}
		return w
	}
	shift := func(kind ShiftKind, v uint16, w int) uint16 {
		full, top := uint32(1)<<(8*w)-1, 8*w-1
		u, c := uint32(v)&full, truth(g.c)
		switch kind {
		case ASL:
			g.c = u>>top != 0
			u = u << 1 & full
		case LSR:
			g.c = u&1 != 0
			u >>= 1
		case ROL:
			g.c = u>>top != 0
			u = (u<<1 | c) & full
		case ROR:
			g.c = u&1 != 0
			u = u>>1 | c<<top
		}
		g.nz(uint16(u), w)
		return uint16(u)
	}
	switch op := raw.(type) {
	case Nop, ConstI:
	case Read:
		return index(op.Seg)
	case Write:
		return index(op.Seg)
	case ReadReg:
		return uint32(g.get(op.Reg, live(op.Reg)))
	case WriteReg:
		g.set(op.Reg, in.src, width(op.Width, op.Reg))
	case IncReg:
		w := live(op.Reg)
		v := g.get(op.Reg, w) + uint16(op.Delta)
		g.set(op.Reg, v, w)
		g.nz(v, w)
	case IncMem:
		g.nz(in.src+uint16(op.Delta), op.Width)
		return index(op.Seg)
	case BitTest:
		v := in.src & g.get(A, op.Width)
		g.z = v == 0
		if !op.ZOnly {
			g.n, g.v = in.src>>(8*op.Width-1)&1 != 0, in.src>>(8*op.Width-2)&1 != 0
		}
	case BitSetMem:
		v := g.get(A, op.Width)
		g.z = in.src&v == 0
		return index(op.Seg)<<16 | uint32(in.src|v)
	case BitClearMem:
		v := g.get(A, op.Width)
		g.z = in.src&v == 0
		return index(op.Seg)<<16 | uint32(in.src&^v)
	case Alu:
		full := uint32(1)<<(8*op.Width) - 1
		l, r := uint32(in.src)&full, uint32(in.rhs)&full
		out := l
		switch op.Kind {
		case And:
			out &= r
		case Or:
			out |= r
		case Xor:
			out ^= r
		case Compare:
			out = l - r
			g.c = l >= r
		case Add, Sub:
			if op.Kind == Sub {
				r ^= full
			}
			out = l + r + truth(g.c)
			g.c = out > full
			g.v = (l^out)&(r^out)>>(8*op.Width-1)&1 != 0
		}
		g.nz(uint16(out), op.Width)
		return out & full
	case Shift:
		return uint32(shift(op.Kind, in.src, op.Width))
	case ShiftRun:
		v := g.get(A, op.Width)
		for range op.Count {
			v = shift(op.Kind, v, op.Width)
		}
		g.set(A, v, width(op.WriteWidth, A))
	case SetFlag:
		if f := g.flag(op.Flag); f != nil {
			*f = op.Value != 0
		}
	case SetNZ:
		g.nz(in.src, op.Width)
	case RepFlags, SepFlags:
		s, _ := StatusFacts(op)
		for bit, f := range map[byte]*bool{0x80: &g.n, 0x40: &g.v, 2: &g.z, 1: &g.c} {
			if s.Mask&bit != 0 {
				*f = s.Set
			}
		}
		if s.Set && s.Mask&0x10 != 0 {
			g.x, g.y = g.x&0xff, g.y&0xff
		}
	case ExchangeAccumulatorBytes:
		g.a = g.a<<8 | g.a>>8
		g.nz(g.a, 1)
	case PushReg:
		if op.Reg == P {
			return truth(g.n) | truth(g.z)<<1 | truth(g.c)<<2 | truth(g.v)<<3
		}
		if IsGeneralRegister(op.Reg) {
			return uint32(g.get(op.Reg, live(op.Reg)))
		}
	case PullReg:
		switch op.Reg {
		case P:
			g.n, g.z, g.c, g.v = in.src&128 != 0, in.src&2 != 0, in.src&1 != 0, in.src&64 != 0
			if in.src&0x10 != 0 { // the restored X flag narrows both indexes
				g.x, g.y = g.x&0xff, g.y&0xff
			}
		case A, X, Y:
			g.set(op.Reg, in.src, live(op.Reg))
			g.nz(in.src, live(op.Reg))
		case DB:
			g.nz(in.src, 1)
		case D:
			g.nz(in.src, 2)
		}
	case Transfer:
		v := in.word
		if IsGeneralRegister(op.Source) {
			v = g.get(op.Source, 2)
		}
		switch op.Destination {
		case S:
			return uint32(v)
		case D:
			g.nz(v, 2)
			return uint32(v)
		}
		w := live(op.Destination)
		if op.Source == S || op.Source == D {
			w = map[Reg]int{A: 2}[op.Destination]
			if w == 0 {
				w = live(op.Destination)
			}
		}
		g.set(op.Destination, v, w)
		g.nz(v, w)
	case CondBranch:
		return truth(*g.flag(op.Flag))
	default:
		t.Fatalf("no concrete model for %T", raw)
	}
	return 0
}

func registerOps(m uint8) []Op {
	x, y := X, Y
	ops := []Op{Nop{}, ConstI{Width: 1}, ExchangeAccumulatorBytes{}}
	for _, s := range []SegRef{{Kind: Direct}, {Kind: AbsoluteBank, Index: &x}, {Kind: Long, Index: &y}, {Kind: DPIndirectX}, {Kind: StackRelativeIndirectY}} {
		for w := 1; w <= 2; w++ {
			ops = append(ops, Read{Seg: s, Width: w}, Write{Seg: s, Width: w}, IncMem{Seg: s, Width: w, Delta: -1})
		}
		w := 2 - int(m)
		ops = append(ops, BitSetMem{Seg: s, Width: w}, BitClearMem{Seg: s, Width: w})
	}
	for _, r := range []Reg{A, X, Y} {
		ops = append(ops, ReadReg{Reg: r}, IncReg{Reg: r, Delta: 1}, IncReg{Reg: r, Delta: -3}, PushReg{Reg: r}, PullReg{Reg: r})
		for w := 0; w <= 2; w++ {
			if r == A || w == 0 {
				ops = append(ops, WriteReg{Reg: r, Width: w})
			}
		}
	}
	for _, p := range [][2]Reg{{A, X}, {A, Y}, {X, A}, {Y, A}, {X, Y}, {Y, X}, {S, X}, {X, S}, {A, S}, {S, A}, {A, D}, {D, A}} {
		ops = append(ops, Transfer{Source: p[0], Destination: p[1]})
	}
	for _, r := range []Reg{P, DB, D} {
		ops = append(ops, PushReg{Reg: r}, PullReg{Reg: r})
	}
	for _, f := range []Reg{N, ZF, C, V} {
		ops = append(ops, CondBranch{Flag: f}, SetFlag{Flag: f, Value: 1}, SetFlag{Flag: f})
	}
	ops = append(ops, SetFlag{Flag: DF, Value: 1}, SetFlag{Flag: I})
	for i := range 256 {
		ops = append(ops, RepFlags{Mask: byte(i)}, SepFlags{Mask: byte(i)})
	}
	for w := 1; w <= 2; w++ {
		ops = append(ops, SetNZ{Width: w}, BitTest{Width: w}, BitTest{Width: w, ZOnly: true})
		for _, k := range []AluKind{Add, Sub, And, Or, Xor, Compare} {
			ops = append(ops, Alu{Kind: k, Width: w})
		}
		for _, k := range []ShiftKind{ASL, LSR, ROL, ROR} {
			ops = append(ops, Shift{Kind: k, Width: w})
		}
		for ww := 0; ww <= 2; ww++ {
			ops = append(ops, ShiftRun{Kind: LSR, Width: w, WriteWidth: ww, Count: 3})
		}
	}
	return ops
}

// Replace every field an operation claims not to read. Nothing it produces
// may change, and every field it claims to keep must survive.
func TestFieldEffectsMatchTheMachine(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	random := func() guest {
		b := r.Intn(16)
		return guest{uint16(r.Intn(65536)), uint16(r.Intn(65536)), uint16(r.Intn(65536)), b&1 != 0, b&2 != 0, b&4 != 0, b&8 != 0}
	}
	const all = FieldAccumulator | FieldX | FieldY | FieldFlags
	for m := range uint8(2) {
		for x := range uint8(2) {
			for _, op := range registerOps(m) {
				e, ok := FieldEffects(op, m, x)
				// Only PLP leaves a field in doubt at known widths.
				pull, _ := op.(PullReg)
				if !ok || e.Def&^e.Maybe != 0 || e.Def != e.Maybe && pull.Reg != P || e.Address&^e.Use != 0 {
					t.Fatalf("%T%+v at %d%d: %+v %v", op, op, m, x, e, ok)
				}
				for range 60 {
					a, noise := random(), random()
					if x == 1 {
						a.x, a.y, noise.x, noise.y = a.x&255, a.y&255, noise.x&255, noise.y&255
					}
					b := a
					b.fields(all&^e.Use, noise)
					in := outside{src: uint16(r.Intn(65536)), rhs: uint16(r.Intn(65536)), word: uint16(r.Intn(65536))}
					ra, rb := a, b
					if va, vb := ra.run(t, op, m, x, in), rb.run(t, op, m, x, in); va != vb {
						t.Fatalf("%T%+v at %d%d reads more than %b: %x and %x", op, op, m, x, e.Use, va, vb)
					}
					kept := ra
					kept.fields(all&^e.Maybe, a)
					if kept != ra {
						t.Fatalf("%T%+v at %d%d writes more than %b: %+v from %+v", op, op, m, x, e.Maybe, ra, a)
					}
					same := ra
					same.fields(e.Def, rb)
					if same != ra {
						t.Fatalf("%T%+v at %d%d: a definition depends on a field outside %b", op, op, m, x, e.Use)
					}
				}
			}
		}
	}
}

// An unknown mode has to cover both of them, in every mix with a known one.
func TestFieldEffectsAtUnknownWidths(t *testing.T) {
	for _, modes := range [][2]uint8{{unknownMode, 0}, {unknownMode, 1}, {0, unknownMode}, {1, unknownMode}, {unknownMode, unknownMode}} {
		for m := range uint8(2) {
			for x := range uint8(2) {
				if modes[0] < 2 && modes[0] != m || modes[1] < 2 && modes[1] != x {
					continue
				}
				for _, op := range registerOps(m) {
					u, ok := FieldEffects(op, modes[0], modes[1])
					e, _ := FieldEffects(op, m, x)
					if !ok || e.Use&^u.Use != 0 || u.Def&^e.Def != 0 || e.Maybe&^u.Maybe != 0 {
						t.Fatalf("%T%+v at %v does not cover %d%d: %+v and %+v", op, op, modes, m, x, u, e)
					}
					// Whole registers must read the byte a write could keep.
					read, _, write := u.whole()
					if e.Maybe&FieldAccumulator != 0 && (!write.Has(A) || e.Def&FieldAccumulator != FieldAccumulator && !read.Has(A)) {
						t.Fatalf("%T%+v at %v lost the other accumulator byte", op, op, modes)
					}
				}
			}
		}
	}
}

func TestRegisterWriteFacts(t *testing.T) {
	for m := range uint8(2) {
		for x := range uint8(2) {
			for _, r := range []Reg{A, X, Y} {
				for width := 0; width <= 2; width++ {
					w, ok := WriteFacts(r, width, m, x)
					if !ok || w.Width != max(width, 1) && width != 0 || w.KeepsHigh != (r == A && w.Width == 1) {
						t.Fatalf("%s width %d at %d%d: %+v", r, width, m, x, w)
					}
				}
			}
			// The destination selects how much of the source moves.
			for _, c := range []struct {
				from, to Reg
				width    int
			}{{A, X, 2 - int(x)}, {A, Y, 2 - int(x)}, {X, A, 2 - int(m)}, {X, Y, 2 - int(x)}, {S, X, 2 - int(x)}, {X, S, 2}, {A, S, 2}, {S, A, 2}, {A, D, 2}, {D, A, 2}} {
				f, ok := TransferFacts(Transfer{Source: c.from, Destination: c.to}, m, x)
				if !ok || f.Source != c.from || f.Reg != c.to || f.Width != c.width || f.KeepsHigh != (c.to == A && c.width == 1) {
					t.Fatalf("%s to %s at %d%d: %+v %v", c.from, c.to, m, x, f, ok)
				}
			}
		}
	}
	for _, c := range []struct {
		r     Reg
		width int
		m, x  uint8
	}{{A, 0, 2, 0}, {X, 0, 0, 2}, {Y, 0, 0, 255}, {A, 3, 0, 0}, {A, -1, 0, 0}, {P, 0, 0, 0}, {PB, 1, 0, 0}} {
		if w, ok := WriteFacts(c.r, c.width, c.m, c.x); ok {
			t.Fatalf("accepted %+v as %+v", c, w)
		}
	}
	// A mode that does not decide the width need not be known.
	if w, ok := WriteFacts(X, 0, 2, 1); !ok || w.Width != 1 {
		t.Fatal("index write depends on M")
	}
	if _, ok := TransferFacts(Transfer{Source: DB, Destination: A}, 0, 0); ok {
		t.Fatal("accepted a transfer the guest does not have")
	}
}

// A later write covers an earlier one exactly when dropping the earlier one
// cannot be seen, at any width the two can run with.
func TestWriteCoversAnEarlierOne(t *testing.T) {
	old := func(later, earlier WriteReg) bool { // the rule as native regions stated it
		return later.Reg != A || later.Width == 2 || earlier.Width == 1 || (later.Width == 0 && earlier.Width == 0)
	}
	for _, r := range []Reg{A, X, Y} {
		for lw := 0; lw <= 2; lw++ {
			for ew := 0; ew <= 2; ew++ {
				later, earlier := WriteReg{Reg: r, Width: lw}, WriteReg{Reg: r, Width: ew}
				visible := false
				for m := range uint8(2) {
					for x := range uint8(2) {
						for _, v := range [][3]uint16{{0x1234, 0xabcd, 0x5678}, {0xffff, 0, 0x00ff}, {0, 0xff00, 0x8001}} {
							a, b := guest{a: v[0], x: v[0], y: v[0]}, guest{a: v[0], x: v[0], y: v[0]}
							a.run(t, earlier, m, x, outside{src: v[1]})
							a.run(t, later, m, x, outside{src: v[2]})
							b.run(t, later, m, x, outside{src: v[2]})
							visible = visible || a != b
						}
					}
				}
				if got := overwrites(later, earlier); got == visible || got != old(later, earlier) {
					t.Fatalf("%s width %d after width %d: covers %v, visible %v", r, lw, ew, got, visible)
				}
			}
		}
	}
	if overwrites(WriteReg{Reg: A, Width: 2}, WriteReg{Reg: X, Width: 2}) || overwrites(WriteReg{Reg: A, Width: 3}, WriteReg{Reg: A}) {
		t.Fatal("covered another register or an invalid width")
	}
}

// A transfer bounds its destination as a live-width assignment would, also
// for TSC and TDC, which have nothing known to carry into both bytes of A.
func TestClockProofTransferWidths(t *testing.T) {
	regs := []Reg{A, X, Y, S, D}
	for m := range uint8(2) {
		for x := range uint8(2) {
			for _, from := range regs {
				for _, to := range regs {
					if from == to {
						continue
					}
					start := ClockProof{a: clockBound{ClockA, 0x1234}, x: clockBound{ClockX, 0x12}, y: clockBound{ClockY, 0x3456}}
					got, want := start, start
					got.Observe([]Op{Transfer{Source: from, Destination: to}}, m, x, false)
					want.assign(to, 0, want.register(from), m, x)
					if got != want {
						t.Fatalf("%s to %s at %d%d: %+v, want %+v", from, to, m, x, got, want)
					}
					// The bound must hold for the value the guest moves.
					for _, v := range []uint16{0, 0x12, 0x1234, 0xffff} {
						src := map[Reg]uint16{A: min(v, 0x1234), X: min(v, 0x12), Y: min(v, 0x3456), S: v, D: v}[from]
						g := guest{a: min(v, 0x1234), x: min(v, 0x12), y: min(v, 0x3456)}
						g.run(t, Transfer{Source: from, Destination: to}, m, x, outside{word: src})
						if IsGeneralRegister(to) && g.get(to, 2) > got.register(to).upper {
							t.Fatalf("%s to %s at %d%d: %04x above %+v", from, to, m, x, g.get(to, 2), got.register(to))
						}
					}
				}
			}
		}
	}
}

// Rules that no other test would miss if they were dropped.
func TestFieldEffectsOfMovesAndIndexedJumps(t *testing.T) {
	const words = FieldAccumulator | FieldX | FieldY
	for m := range uint8(3) {
		if e, ok := FieldEffects(BlockMove{}, m, 0); !ok || e.Use != words || e.Def != words || e.Maybe != words {
			t.Fatalf("block move: %+v %v", e, ok)
		}
	}
	if e, ok := FieldEffects(IndirectGoto{Seg: SegRef{Kind: AbsoluteIndirectX}}, 0, 0); !ok || e.Use != FieldX {
		t.Fatalf("JMP (abs,X): %+v %v", e, ok)
	}
	zero, one := uint8(0), uint8(1)
	if e, _ := FieldEffects(PushReg{Reg: A, StaticM: &zero}, 1, 0); e.Use != FieldAccumulator {
		t.Fatalf("word push: %+v", e)
	}
	if e, _ := FieldEffects(PullReg{Reg: A, StaticM: &one}, 0, 0); e.Def != FieldA|FieldNZ {
		t.Fatalf("byte pull: %+v", e)
	}
	for _, f := range []Reg{M, XF} {
		if _, ok := FieldEffects(SetFlag{Flag: f}, 0, 0); ok {
			t.Fatalf("a write of %s is a width change", f)
		}
	}
	// PLP may clear the index high bytes. A whole-register owner then both
	// reads and writes X and Y, and no width makes that a certain write.
	e, ok := FieldEffects(PullReg{Reg: P}, 0, 0)
	read, _, write := e.whole()
	if !ok || e.Def != FieldFlags || e.Maybe != FieldFlags|FieldX|FieldY || !read.Has(X) || !read.Has(Y) || !write.Has(X) || read.Has(A) {
		t.Fatalf("PLP: %+v reads %b writes %b", e, read, write)
	}
	if w, ok := WriteFacts(DB, 0, 0, 0); !ok || w.Width != 1 || w.KeepsHigh {
		t.Fatalf("DB is one byte: %+v", w)
	}
	if e, ok := scalarEffects(ReadReg{Reg: P}); !ok || e.read != ChangedP {
		t.Fatalf("a read of P: %+v", e)
	}
	if e, _ := scalarEffects(Transfer{Source: A, Destination: X}); e.read&ChangedP == 0 || e.write&ChangedP == 0 {
		t.Fatalf("a transfer rewrites N and Z inside P: %+v", e)
	}
	if read, _ := (RegisterStack{Reg: X, Width: 2, Pull: true}).effects(); read&ChangedP == 0 {
		t.Fatal("a pull rewrites N and Z inside P")
	}
}

// The selector keeps a byte bound through a byte transfer, and gives up
// the high byte when a wide index takes an unknown B along.
func TestSelectorTransfers(t *testing.T) {
	k, a, out := Value{ID: 1}, Value{ID: 2}, Value{ID: 3}
	and := []Op{ConstI{Value: 6, Width: 1, Out: k}, ReadReg{Reg: A, Out: a}, Alu{Kind: And, LHS: a, RHS: k, Width: 1, Out: &out}, WriteReg{Reg: A, Src: out}}
	lda := []Op{ConstI{Value: 9, Width: 1, Out: k}, WriteReg{Reg: A, Src: k}, SetNZ{Src: k, Width: 1}}
	tax := []Op{Transfer{Source: A, Destination: X}}
	if got := SelectorBounds([][]Op{lda, tax}, 1, 1); got != value.Exactly(9) {
		t.Errorf("LDA, TAX at eight bits: %+v", got)
	}
	if got := SelectorBounds([][]Op{and, tax}, 1, 1); got.Max != 6 {
		t.Errorf("AND, TAX at eight bits: %+v", got)
	}
	if got := SelectorBounds([][]Op{lda, tax}, 1, 0); got.Min != 9 || got.Max != 0xff09 || !got.Contains(0x1209) || got.Contains(0x120a) {
		t.Errorf("LDA, TAX into a wide X: %+v", got)
	}
}

// A byte written to A leaves B unbounded, whatever the byte is. A later TAX
// with a wide X carries that B into the index.
func TestClockProofKeepsTheHighByteInDoubt(t *testing.T) {
	load := []Op{ConstI{Value: 5, Width: 1, Out: Value{ID: 1}}, WriteReg{Reg: A, Src: Value{ID: 1}}}
	p := NewClockProof()
	p.Observe(load, 1, 0, false)
	p.Observe([]Op{Transfer{Source: A, Destination: X}}, 1, 0, false)
	if p.a.upper != 65535 || p.x.upper != 65535 {
		t.Fatalf("bounded B: %+v %+v", p.a, p.x)
	}
	p = NewClockProof()
	p.Observe([]Op{ConstI{Value: 5, Width: 2, Out: Value{ID: 1}}, WriteReg{Reg: A, Src: Value{ID: 1}}}, 0, 0, false)
	p.Observe([]Op{Transfer{Source: A, Destination: X}}, 0, 0, false)
	if p.a.upper != 5 || p.x.upper != 5 {
		t.Fatalf("lost a word bound: %+v %+v", p.a, p.x)
	}
	// An index at eight bits is clipped, since its high byte is cleared.
	p = NewClockProof()
	p.Observe([]Op{Transfer{Source: A, Destination: Y}}, 0, 1, false)
	if p.y.upper != 255 {
		t.Fatalf("a byte index above 255: %+v", p.y)
	}
}
