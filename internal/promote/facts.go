package promote

import (
	"fmt"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

// A base describes what is proved about the data bank or the direct page.
// Low means an ordinary access through it lands in low work RAM: the bank
// maps $0000-$1FFF there, or the page leaves room for every indexed operand.
type baseKind uint8

const (
	baseAny baseKind = iota
	baseLow
	baseConst
)

type base struct {
	kind baseKind
	c    uint32
}

// fieldOffset separates an array in work RAM, indexed by a wide register, from
// a register that holds the whole address. The second can point anywhere, so
// it goes to the bus and asks nothing of the data bank.
const fieldOffset = 0x100

// directLimit keeps D + 8-bit operand + 8-bit index + a word in low RAM.
const directLimit = 0x1e00

func lowBank(b uint32) bool {
	w, ok := ir.WorkRAMBank(byte(b))
	return ok && w.Low()
}

func (b base) joinBank(o base) base {
	if b == o {
		return b
	}
	if b.low(lowBank) && o.low(lowBank) {
		return base{kind: baseLow}
	}
	return base{}
}
func lowPage(d uint32) bool { return d <= directLimit && d&1 == 0 }
func (b base) joinPage(o base) base {
	if b == o {
		return b
	}
	if b.low(lowPage) && o.low(lowPage) {
		return base{kind: baseLow}
	}
	return base{}
}
func (b base) low(test func(uint32) bool) bool {
	return b.kind == baseLow || b.kind == baseConst && test(b.c)
}

// implies checks that a value known as b satisfies what a body assumes.
func (b base) implies(assumed base, test func(uint32) bool) bool {
	if assumed.kind == baseConst {
		return b == assumed
	}
	return b.low(test)
}

// facts hold on entry to an operation. depth counts bytes pushed since the
// routine was entered. pushed names constant bytes on top of that stack; any
// store or call forgets them, because either could have replaced the bytes.
type facts struct {
	seen  bool
	depth int
	// free says the routine pointed S at a buffer, to fill or read it with
	// pushes and pulls. depth then counts from a pointer of its own, which the
	// end of every block brings up to date by slid bytes. home is the depth in
	// the routine's own frame that it left.
	free       bool
	home, slid int
	// decimal says ADC and SBC work on decimal digits. Every routine is
	// entered and left in binary mode.
	decimal bool
	db, d   base
	// entryDB and entryD say the base may still be the caller's, so relying on
	// what is known about it relies on the entry check.
	entryDB, entryD bool
	// restored says D was just pulled from the stack. Nearly always that puts
	// back what the routine was entered with, which one comparison confirms.
	restored bool
	// objects has the index registers that seem to hold an object's address in
	// work RAM. It only says what is worth a test.
	objects state
	// lowBank has the index registers for which DB seems to map low work RAM.
	// A pointer alone does not tell, because a copy can go to bank $7F as well.
	// A field of a record does. Relying on it costs an entry check, and a wrong
	// guess costs the whole routine.
	lowBank state
	a       num // sixteen-bit accumulator, when M is clear
	lo, hi  num // its halves, when M is set
	x, y    num
	pushed  value.Stack
	carry   int8 // 0 or 1 when proved, else -1
	// traced says a guess will do: what the routine pushed is taken to stay,
	// though a store might reach it.
	traced bool
	// flags says which register the live N, Z and C describe.
	flags ir.FlagSource
}

// returnTo gives the address a return from code in bank goes to, if this
// routine pushed constants for it.
func (f *facts) returnTo(bank uint32, long bool) (uint32, bool) {
	if long {
		image, ok := f.pushed.Constant(3)
		return ir.ReturnTarget(byte(image>>16), uint16(image)), ok
	}
	word, ok := f.pushed.Constant(2)
	return ir.ReturnTarget(byte(bank), uint16(word)), ok
}

func (f *facts) index(r ir.Reg) *num {
	if r == ir.X {
		return &f.x
	}
	return &f.y
}

func (f *facts) trusts(index ir.Reg) bool { return f.lowBank&register(index, 0) != 0 }

func (f facts) join(o facts) facts {
	if !f.seen {
		return o
	}
	f.joinBases(&o)
	f.entryDB, f.entryD = f.entryDB || o.entryDB, f.entryD || o.entryD
	f.restored = f.restored && o.restored
	f.a, f.lo, f.hi = f.a.Join(o.a), f.lo.Join(o.lo), f.hi.Join(o.hi)
	f.x, f.y = f.x.Join(o.x), f.y.Join(o.y)
	if f.carry != o.carry {
		f.carry = -1
	}
	f.forget()
	return f
}

// joinBases merges what is known about the bases and the pushed bytes. Both
// paths must have the same depth, or the owner has to settle on one.
func (f *facts) joinBases(o *facts) {
	f.db, f.d = f.db.joinBank(o.db), f.d.joinPage(o.d)
	f.pushed = f.pushed.Join(o.pushed)
}

func (f *facts) forget() { f.flags = ir.FlagSource{} }

// equal decides whether a block has to be visited again. The flag source is
// part of it: a join drops the source, and a block that keeps the one of its
// first predecessor would refine a register by a comparison another path
// never made.
func (f facts) equal(o facts) bool {
	return f.seen == o.seen && f.sameMode(&o) && f.flags == o.flags && f.db == o.db && f.d == o.d && f.a == o.a &&
		f.lo == o.lo && f.hi == o.hi && f.x == o.x && f.y == o.y && f.carry == o.carry &&
		f.entryDB == o.entryDB && f.entryD == o.entryD && f.restored == o.restored && slices.Equal(f.pushed, o.pushed)
}

// sameMode says both leave S in the same place, as far as code compiled for
// one of them can tell, and the decimal flag alike.
func (f *facts) sameMode(o *facts) bool {
	return f.depth == o.depth && f.free == o.free && (!f.free || f.home == o.home) && f.decimal == o.decimal
}

func (f *facts) widen(m, x uint8) {
	f.a, f.lo, f.hi = below(2), below(1), below(1)
	f.x, f.y = below(ir.RegisterWidth(ir.X, m, x)), below(ir.RegisterWidth(ir.Y, m, x))
}

// setM converts the accumulator facts when its width changes.
func (f *facts) setM(from, to uint8) {
	switch {
	case from == 0 && to == 1:
		f.lo, f.hi = f.a.Low(), f.a.High()
	case from == 1 && to == 0:
		f.a = value.Word(f.hi, f.lo)
	}
}

// word is the whole register, as a sixteen-bit transfer reads it.
func (f *facts) word(r ir.Reg, m uint8) num {
	switch r {
	case ir.A:
		if m != 0 {
			return value.Word(f.hi, f.lo)
		}
		return f.a
	case ir.X, ir.Y:
		return *f.index(r)
	case ir.D:
		if f.d.kind == baseConst {
			return exactly(f.d.c)
		}
	}
	return below(2)
}

// assign applies the shared write rule to A, X or Y at the widths of the
// operation. A byte written to A leaves the other half alone.
func (f *facts) assign(w ir.RegisterWrite, v num, m uint8) {
	if w.Width == 1 && v.Max > 0xff {
		v = v.Low()
	}
	switch {
	case w.Reg != ir.A:
		*f.index(w.Reg) = v
	case m == 0 && w.KeepsHigh:
		f.a = value.Word(f.a.High(), v)
	case m == 0:
		f.a = v
	case w.KeepsHigh:
		f.lo = v
	default:
		f.lo, f.hi = v.Low(), v.High()
	}
}

func (f *facts) narrowIndexes() { f.x, f.y = f.x.Low(), f.y.Low() }

func (f *facts) push(v num, width int) {
	f.pushed = f.pushed.Push(v, width)
	f.depth += width
}

// pull returns the byte, or a word if both of its bytes are constant.
func (f *facts) pull(width int) num {
	f.depth -= width
	rest, v := f.pushed.Pull(width)
	f.pushed = rest
	return v
}

// place is a classified memory operand. A ram place is an offset expression
// into work RAM. A checked one is in low RAM only if it is under $2000, and
// otherwise goes to the bus. Everything else is a bus access.
type place struct {
	kind        placeKind
	offset      string // ram and checked, from the start of work RAM
	ea          string // checked and bus, a 24-bit guest address
	even        bool
	usesDB      bool // relies on something known about DB, or on D below
	usesD       bool
	readsDB     bool // the address needs the live value
	readsD      bool
	stack       bool
	frame       string // the pointer rel counts from
	rel         int    // stack byte relative to the entry S
	constant    bool
	constantPos uint32
}
type placeKind uint8

const (
	placeBus placeKind = iota
	placeRAM
	placeChecked
)

func indexName(r ir.Reg) string {
	if r == ir.X {
		return "x"
	}
	return "y"
}

// classify must agree with codegen.addressExpression on every address.
func (f *facts) classify(s ir.SegRef, width int) (place, bool) {
	last := uint32(width - 1)
	var idx *num
	var reg string
	if s.Index != nil {
		idx, reg = f.index(*s.Index), indexName(*s.Index)
	}
	span := func(p place, start uint32, bank uint32, limit uint32) (place, bool) {
		// start is the unindexed ram offset, limit the first byte past the window.
		if idx == nil {
			if start+last >= limit {
				return p, false
			}
			p.offset, p.constant, p.constantPos = fmt.Sprintf("0x%xu", start), true, start
			p.even = start&1 == 0
			return p, true
		}
		if !idx.Fits(start, width, limit) {
			return p, false
		}
		p.offset = fmt.Sprintf("0x%xu + %s", start, reg)
		p.even = idx.Bits > 0 && (start+idx.Rem)&1 == 0
		return p, true
	}
	switch s.Kind {
	case ir.WorkRAM:
		return span(place{kind: placeRAM}, s.Offset, 0, 0x20000)
	case ir.Direct:
		if f.d.kind == baseConst {
			start := f.d.c + s.Offset
			if p, ok := span(place{kind: placeRAM, usesD: true}, start, 0, 0x2000); ok {
				return p, true
			}
			if idx != nil && start < 0x2000 {
				address := fmt.Sprintf("(uint16)(0x%xu + %s)", start, reg)
				if start+idx.Max <= 0xffff {
					address = fmt.Sprintf("0x%xu + %s", start, reg)
				}
				return place{kind: placeChecked, usesD: true, offset: address, ea: address,
					even: idx.Bits > 0 && (start+idx.Rem)&1 == 0}, true
			}
			p := place{kind: placeBus, usesD: true, ea: fmt.Sprintf("0x%xu", start&0xffff)}
			if idx != nil {
				p.ea = fmt.Sprintf("(uint16)(0x%xu + %s)", start&0xffff, reg)
			}
			return p, true
		}
		p := place{kind: placeRAM, usesD: true, readsD: true, offset: fmt.Sprintf("d + 0x%xu", s.Offset), even: s.Offset&1 == 0}
		if idx != nil {
			p.offset += " + " + reg
			p.even = idx.Bits > 0 && (s.Offset+idx.Rem)&1 == 0
			if directLimit+s.Offset+idx.Max+last >= 0x2000 {
				// The sum wraps inside bank zero.
				p.kind, p.offset = placeChecked, "(uint16)("+p.offset+")"
				p.ea = p.offset
			}
		}
		return p, true
	case ir.AbsoluteBank, ir.Long:
		bank, fixed := uint32(0), false
		relies := s.Kind == ir.AbsoluteBank && f.db.kind == baseConst
		if s.Kind == ir.Long {
			fixed = true
			if s.Bank != nil {
				bank = uint32(*s.Bank)
			}
		} else if f.db.kind == baseConst {
			bank, fixed = f.db.c, true
		}
		offset := s.Offset & 0xffff
		dynamic := func() place {
			p := place{kind: placeBus, usesDB: relies, readsDB: !fixed, ea: fmt.Sprintf("(db << 16) + 0x%xu", offset)}
			if fixed {
				p.ea = fmt.Sprintf("0x%06xu", bank<<16|offset)
			}
			if idx != nil {
				// An index carries into the next bank.
				p.ea += " + " + reg
			}
			return p
		}
		if fixed {
			window, _ := ir.WorkRAMBank(byte(bank))
			start, inside := window.Address(offset)
			if inside {
				if p, ok := span(place{kind: placeRAM, usesDB: relies}, start, bank, window.Limit); ok {
					return p, true
				}
			}
			p := dynamic()
			if inside && !window.Full() && idx != nil {
				p.kind, p.offset = placeChecked, fmt.Sprintf("0x%xu + %s", offset, reg)
				p.even = idx.Bits > 0 && (offset+idx.Rem)&1 == 0
			}
			return p, true
		}
		if offset < 0x2000 {
			if p, ok := span(place{kind: placeRAM, usesDB: true}, offset, 0, 0x2000); ok {
				return p, true
			}
			if idx != nil && (offset >= fieldOffset || idx.Max < 0x2000 || f.trusts(*s.Index) && f.objects&register(*s.Index, 0) != 0) {
				p := dynamic()
				p.kind, p.usesDB = placeChecked, true
				p.offset = fmt.Sprintf("0x%xu + %s", offset, reg)
				p.even = idx.Bits > 0 && (offset+idx.Rem)&1 == 0
				return p, true
			}
		}
		return dynamic(), true
	case ir.Stack:
		rel := int(s.Offset) - f.depth
		return place{kind: placeRAM, stack: true, rel: rel}, true
	case ir.DPIndirect, ir.DPIndirectX, ir.DPIndirectLong, ir.StackRelativeIndirectY:
		return place{kind: placeBus}, true // the emitter loads the pointer first
	}
	return place{}, false
}
