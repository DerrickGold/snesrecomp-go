package ir

import (
	"math/bits"

	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

// ModularCarry is the carry with which ADC and SBC compute exactly a+b and
// a-b at their width. The caller must rule out decimal mode.
func ModularCarry(kind AluKind) (int, bool) {
	switch kind {
	case Add:
		return 0, true
	case Sub:
		return 1, true
	}
	return 0, false
}

// Displacement is the signed step of ADC # or SBC # in binary mode, if the
// carry input makes it modular. The register still wraps at the width.
func (f ImmediateFact) Displacement(carry int) (int, bool) {
	want, ok := ModularCarry(f.ALU.Kind)
	if !ok || carry != want {
		return 0, false
	}
	delta := int(int16(f.Literal.Value))
	if f.ALU.Width == 1 {
		delta = int(int8(f.Literal.Value))
	}
	if f.ALU.Kind == Sub {
		delta = -delta
	}
	return delta, true
}

// PossibleBits evaluates the data result on possible one bits, for either
// carry. Decimal means that BCD arithmetic cannot be ruled out.
func PossibleBits(kind AluKind, width int, a, b value.Possible, decimal bool) value.Possible {
	all := value.AnyBits(width)
	switch kind {
	case And:
		return a & b & all
	case Or, Xor:
		return (a | b) & all
	case Add:
		if !decimal {
			// The largest sum bounds every bit, including the carries. Stray
			// bits above the operand width only make it larger.
			return value.Possible(1<<bits.Len32(uint32(a)+uint32(b)+1)-1) & all
		}
	}
	return all
}

// PossibleShift keeps only the bits of the operand width. A rotate brings in
// an unknown carry and has no useful bound.
func PossibleShift(kind ShiftKind, width, count int, src value.Possible) value.Possible {
	all := value.AnyBits(width)
	if count < 1 {
		return all
	}
	switch kind {
	case LSR:
		return src & all >> count
	case ASL:
		return src << count & all
	}
	return all
}
