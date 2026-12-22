package regions

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

// A spilled contribution can be added on either side of ADC. Carry,
// width and overflow matter even though the access pattern looks identical.
func TestLookupIndexArithmetic(t *testing.T) {
	raw := lookupValue{width: 2, term: &LookupIndex{Mask: 0xffff, Scale: 1}}
	alu := ir.Alu{Width: 2, Kind: ir.Add}
	trace := lookupTrace{p: &LookupChain{}, regs: map[ir.Reg]lookupValue{}}
	for _, bits := range []uint32{7, 31, 127, 255} {
		low := trace.arithmetic(ir.Alu{Width: 2, Kind: ir.And}, raw, lookupValue{literal: true, value: bits})
		trace.regs[ir.A] = low
		trace.instruction([]ir.Op{ir.ExchangeAccumulatorBytes{}})
		swapped := trace.regs[ir.A]
		trace.instruction([]ir.Op{ir.ShiftRun{Kind: ir.LSR, Width: 2, Count: 4}})
		fused := trace.regs[ir.A]
		if !trace.carryClear || fused.term == nil {
			t.Fatal("missing masked shift")
		}
		for range 4 {
			swapped = trace.shift(swapped, ir.LSR, 2, 1)
		}
		if !trace.carryClear || swapped.term == nil || *swapped.term != *fused.term {
			t.Fatal("fused and individual shifts disagree")
		}
		offset := lookupValue{width: 2, term: &LookupIndex{OffsetMax: 15}}
		for _, first := range []bool{true, false} {
			x, y := offset, fused
			if first {
				x, y = y, x
			}
			trace.carryClear = true
			got := trace.arithmetic(alu, x, y).term
			if got == nil || got.Mask != bits || got.Scale != 16 || got.OffsetMax != 15 {
				t.Fatalf("bad scaled index %+v", got)
			}
			for v := uint32(0); v < 65536; v++ {
				actual := uint32(uint16((v&bits)<<8) >> 4)
				if actual != (v&got.Mask)*got.Scale || actual+15 > got.maxIndex() {
					t.Fatalf("input %x outside %+v", v, got)
				}
			}
			if trace.arithmetic(alu, x, y).term != nil {
				t.Fatal("reused carry across ADC")
			}
		}
	}
	trace.carryClear = true
	if trace.arithmetic(alu, raw, lookupValue{term: &LookupIndex{OffsetMax: 1}}).term != nil {
		t.Fatal("unbounded carry into the bank")
	}
	if trace.shift(raw, ir.ASL, 2, 16).term != nil || trace.shift(raw, ir.LSR, 2, 1).term != nil || trace.shift(raw, ir.ASL, 1, 1).term != nil {
		t.Fatal("retained invalid scale")
	}
}

// A payload or a table entry is identified by its bytes. Any write which
// delivers fewer of them, or a transfer that adds an unknown B, ends that.
func TestLookupIdentityNeedsEveryByte(t *testing.T) {
	const wide, narrow = 0, 1
	literal := func(v uint32, w int) lookupValue { return lookupValue{literal: true, value: v, width: w} }
	transfer := func(from, to ir.Reg) []ir.Op { return []ir.Op{ir.Transfer{Source: from, Destination: to}} }
	table := lookupValue{table: true, width: 2, term: &LookupIndex{Mask: 1, Scale: 1}}
	payload := lookupValue{load: 1, width: 1}
	for _, c := range []struct {
		name string
		m, x byte
		from ir.Reg
		v    lookupValue
		ins  []ir.Op
		to   ir.Reg
		want lookupValue
	}{
		{"TAX adds B", narrow, wide, ir.A, literal(5, 1), transfer(ir.A, ir.X), ir.X, lookupValue{}},
		{"TAY adds B to a payload", narrow, wide, ir.A, payload, transfer(ir.A, ir.Y), ir.Y, lookupValue{}},
		{"TAX of a byte", narrow, narrow, ir.A, literal(5, 1), transfer(ir.A, ir.X), ir.X, literal(5, 1)},
		{"TAX of a whole word at M=1", narrow, wide, ir.A, literal(0x1234, 2), transfer(ir.A, ir.X), ir.X, literal(0x1234, 2)},
		{"TXA is zero extended", wide, narrow, ir.X, literal(5, 1), transfer(ir.X, ir.A), ir.A, literal(5, 1)},
		{"TAX cuts a literal", wide, narrow, ir.A, literal(0x1234, 2), transfer(ir.A, ir.X), ir.X, literal(0x34, 1)},
		{"TAX cuts a table entry", wide, narrow, ir.A, table, transfer(ir.A, ir.X), ir.X, lookupValue{width: 1}},
		{"TXA cuts a table entry", narrow, wide, ir.X, table, transfer(ir.X, ir.A), ir.A, lookupValue{width: 1}},
		{"TAX of a table entry", wide, wide, ir.A, table, transfer(ir.A, ir.X), ir.X, table},
		{"INX wraps at the live width", wide, narrow, ir.X, literal(255, 1), []ir.Op{ir.IncReg{Reg: ir.X, Delta: 1}}, ir.X, literal(0, 1)},
		{"INC A below an unknown B", wide, wide, ir.A, literal(255, 1), []ir.Op{ir.IncReg{Reg: ir.A, Delta: 1}}, ir.A, lookupValue{}},
	} {
		tr := lookupTrace{p: &LookupChain{}, regs: map[ir.Reg]lookupValue{c.from: c.v}, narrow: c.m<<5 | c.x<<4}
		if !tr.instruction(c.ins) {
			t.Fatalf("%s: rejected", c.name)
		}
		if got := tr.regs[c.to]; got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// Possible bits follow the same write rule. Compare with a register file.
func TestLookupMasksFollowPartialWrites(t *testing.T) {
	plan := &LookupPlan{LookupChain: LookupChain{Bank: 0x7f, DPBytes: 16}}
	regs := []ir.Reg{ir.A, ir.X, ir.Y}
	for seed := range uint32(20000) {
		next := seed*2654435761 + 12345
		random := func(n uint32) uint32 {
			next ^= next << 13
			next ^= next >> 17
			next ^= next << 5
			return next % n
		}
		m, x := byte(random(2)), byte(random(2))
		var s lookupMasks
		reg := map[ir.Reg]uint16{}
		for _, r := range regs {
			v := uint16(random(65536))
			if r != ir.A && x == 1 {
				v &= 255
			}
			reg[r], s[lookupSlot(r)] = v, value.Possible(v|uint16(random(65536)))
		}
		if x == 1 {
			s[maskX], s[maskY] = s[maskX]&255, s[maskY]&255
		}
		for range 6 {
			from, to := regs[random(3)], regs[random(3)]
			var ins []ir.Op
			v, w := reg[from], ir.RegisterWidth(to, m, x)
			switch random(4) {
			case 0:
				v = uint16(random(65536))
				ins = []ir.Op{ir.ConstI{Value: uint32(v), Width: 2, Out: ir.Value{ID: 1}}, ir.WriteReg{Reg: to, Src: ir.Value{ID: 1}}}
			case 1:
				ins = []ir.Op{ir.ExchangeAccumulatorBytes{}}
				to, v, w = ir.A, reg[ir.A]<<8|reg[ir.A]>>8, 2
			case 2:
				mask := byte(0x10 << random(2))
				set := random(2) == 1
				if set {
					ins = []ir.Op{ir.SepFlags{Mask: mask}}
				} else {
					ins = []ir.Op{ir.RepFlags{Mask: mask}}
				}
				if set && mask == 0x10 {
					reg[ir.X], reg[ir.Y] = reg[ir.X]&255, reg[ir.Y]&255
				}
				to, v, w = ir.A, reg[ir.A], 2
			default:
				if from == to {
					continue
				}
				ins = []ir.Op{ir.Transfer{Source: from, Destination: to}}
			}
			switch {
			case w == 2:
				reg[to] = v
			case to == ir.A:
				reg[to] = reg[to]&0xff00 | v&255
			default:
				reg[to] = v & 255
			}
			if !s.transfer(ins, plan, &m, &x) {
				t.Fatalf("rejected %+v", ins)
			}
			for _, r := range regs {
				if reg[r]&^uint16(s[lookupSlot(r)]) != 0 {
					t.Fatalf("%+v at %d%d: %s=%04x has bits outside %04x", ins, m, x, r, reg[r], s[lookupSlot(r)])
				}
			}
		}
	}
}

// A counter is seeded by all of its bytes. A byte literal written as a word
// takes an unknown B along.
func TestLookupCounterSeedNeedsItsWidth(t *testing.T) {
	store := ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Offset: 0x10}, Width: 2}
	for _, c := range []struct {
		v    lookupValue
		want bool
	}{
		{lookupValue{literal: true, value: 5, width: 2}, true},
		{lookupValue{literal: true, value: 5, width: 1}, false},
		{lookupValue{width: 2}, false},
		{lookupValue{literal: true, width: 2}, false},
	} {
		tr := lookupTrace{p: &LookupChain{Loop: &LookupLoop{CounterDP: 0x10, Width: 2}}, dp: map[uint32]lookupValue{}, regs: map[ir.Reg]lookupValue{}}
		if got := tr.write(store, c.v); got != c.want || got && tr.p.Loop.Seed != 5 {
			t.Errorf("%+v: %v, seed %d", c.v, got, tr.p.Loop.Seed)
		}
	}
}
