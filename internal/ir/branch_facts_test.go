package ir

import (
	"math/rand"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

// near returns bounds that contain v, with an end at it half of the time.
func near(r *rand.Rand, v uint32, width int) value.Bounds {
	n := value.Bounds{Min: v - min(v, uint32(r.Intn(4))), Max: min(value.Mask(width), v+uint32(r.Intn(4))), Bits: uint8(r.Intn(3))}
	switch r.Intn(5) {
	case 0:
		return value.Exactly(v)
	case 1:
		n.Min = 0
	case 2:
		n.Max = value.Mask(width)
	}
	n.Rem = v & (1<<n.Bits - 1)
	return n
}

// Run the instruction that sets the flags, then look at the edge the branch
// really takes. The register has to be inside what that edge proves.
func TestFlagSourceKeepsTheValueOnItsEdge(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	edges := []uint32{0, 1, 2, 0x7f, 0x80, 0x81, 0xfe, 0xff, 0x100, 0x7fff, 0x8000, 0x8001, 0xffff}
	narrowed := map[Reg]int{}
	for range 400000 {
		width := 1 + r.Intn(2)
		mask := value.Mask(width)
		pick := func() uint32 {
			if r.Intn(3) != 0 {
				return edges[r.Intn(len(edges))] & mask
			}
			return uint32(r.Intn(0x10000)) & mask
		}
		v, carry := pick(), r.Intn(2) == 1
		known, result := near(r, v, width), v
		var s FlagSource
		switch r.Intn(3) {
		case 0:
			bound := pick()
			s, result, carry = CompareSource(X, width, bound), v-bound, v >= bound
		case 1:
			op := IncReg{Reg: X, Delta: []int{-2, -1, 1}[r.Intn(3)]}
			s = StepSource(op, width, known)
			v, known = (v+uint32(op.Delta))&mask, known.Add(op.Delta, width)
			result = v
		default:
			s = ResultSource(X, width)
		}
		result &= mask
		for flag, set := range map[Reg]bool{C: carry, ZF: result == 0, N: result > mask/2, V: r.Intn(2) == 1} {
			got := s.Refine(known, flag, set)
			if !got.Contains(v) {
				t.Fatalf("%+v with %s=%v lost %#x: %+v became %+v", s, flag, set, v, known, got)
			}
			if got != known {
				narrowed[flag]++
			}
		}
	}
	for _, flag := range []Reg{C, ZF, N} {
		if narrowed[flag] == 0 {
			t.Errorf("%s never proved anything", flag)
		}
	}
	if narrowed[V] != 0 {
		t.Error("V says nothing about the register")
	}
}

func TestFlagSourceEdges(t *testing.T) {
	all := value.Below(2)
	dex := IncReg{Reg: X, Delta: -1}
	for _, c := range []struct {
		name string
		s    FlagSource
		flag Reg
		set  bool
		want value.Bounds
	}{
		{"unknown source", FlagSource{}, ZF, true, all},
		{"below", CompareSource(X, 2, 9), C, false, value.Bounds{Max: 8}},
		{"not below", CompareSource(X, 2, 9), C, true, value.Bounds{Min: 9, Max: 0xffff}},
		{"below zero is a dead edge", CompareSource(X, 2, 0), C, false, all},
		{"carry of an older operation", ResultSource(X, 2), C, false, all},
		{"zero", ResultSource(X, 2), ZF, true, value.Exactly(0)},
		{"not zero", ResultSource(X, 2), ZF, false, value.Bounds{Min: 1, Max: 0xffff}},
		{"DEX did not wrap", StepSource(dex, 2, value.Bounds{Max: 9}), N, false, value.Bounds{Max: 8}},
		{"DEX from any value", StepSource(dex, 2, all), N, false, all},
		{"DEX from zero always wraps", StepSource(dex, 2, value.Exactly(0)), N, false, all},
		{"DEX wrapped", StepSource(dex, 2, value.Bounds{Max: 9}), N, true, all},
		{"INX", StepSource(IncReg{Reg: X, Delta: 1}, 2, value.Bounds{Max: 9}), N, false, all},
	} {
		if got := c.s.Refine(all, c.flag, c.set); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	for _, takeIf := range []int{0, 1} {
		b := CondBranch{Flag: C, TakeIf: takeIf}
		if b.FlagOn(true) != (takeIf == 1) || b.FlagOn(false) != (takeIf == 0) {
			t.Errorf("wrong flag on the edges of %+v", b)
		}
	}
}

// Only a constant operand of the compared width with all of its flags is a
// source. A memory operand has no bound.
func TestCompareFlagSource(t *testing.T) {
	compare := func(v uint32, omit ContinuationState) []Op {
		return []Op{ConstI{Value: v, Width: 1, Out: Value{1}}, ReadReg{Reg: Y, Out: Value{2}}, Alu{Kind: Compare, LHS: Value{2}, RHS: Value{1}, Width: 1, Omit: omit}}
	}
	memory := compare(0, 0)
	memory[0] = Read{Width: 1, Out: Value{1}}
	for _, c := range []struct {
		name string
		ins  []Op
		ok   bool
	}{{"CPY #", compare(255, 0), true}, {"wide literal", compare(256, 0), false}, {"C removed", compare(3, ChangedC), false}, {"CPY memory", memory, false}} {
		f, valid := CompareFacts(c.ins)
		s, ok := f.FlagSource()
		if !valid || ok != c.ok || ok && s != CompareSource(Y, 1, 255) {
			t.Errorf("%s: %+v %v %v", c.name, s, valid, ok)
		}
	}
}
