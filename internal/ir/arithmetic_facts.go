package ir

import "github.com/DerrickGold/snesrecomp-go/internal/ir/value"

// ArithmeticBounds evaluates the data result, independently of flag
// liveness. A carry of -1 admits both inputs. Decimal means that BCD
// arithmetic cannot be ruled out and binary bounds are unsafe.
func ArithmeticBounds(kind AluKind, width int, a, b value.Bounds, carry int8, decimal bool) value.Bounds {
	all := value.Below(width)
	if width != 1 && width != 2 || a.Max > all.Max || b.Max > all.Max {
		return all
	}
	switch kind {
	case And:
		if b.Known() {
			return a.And(b.Min)
		}
		if a.Known() {
			return b.And(a.Min)
		}
		return value.Bounds{Max: min(a.Max, b.Max)}
	case Xor:
		if b.Known() && b.Min == all.Max {
			return value.Bounds{Min: all.Max - a.Max, Max: all.Max - a.Min}
		}
	case Add, Sub:
		if decimal || carry < -1 || carry > 1 {
			return all
		}
		if kind == Sub {
			// SBC computes a + ~b + carry at the current width.
			if b.Known() && carry >= 0 {
				return a.Add(-int(b.Min)-1+int(carry), width)
			}
			b.Min, b.Max = all.Max-b.Max, all.Max-b.Min
			b.Rem = ^b.Rem & (1<<b.Bits - 1)
		}
		return value.Sum(a, b, carry, width)
	}
	return all
}

// ShiftBounds preserves the guest width on each individual shift.
// Rotates consume carry and cannot use the logical shift proof.
func ShiftBounds(kind ShiftKind, width, count int, src value.Bounds) value.Bounds {
	if width != 1 && width != 2 || src.Max > value.Mask(width) || count < 1 || count > 8*width {
		return value.Below(width)
	}
	for range count {
		switch kind {
		case ASL:
			src = src.Shl(width)
		case LSR:
			src = src.Shr()
		default:
			return value.Below(width)
		}
	}
	return src
}

// ShiftCarry is the bit one shift or rotate of a value moves into C. A
// rotate also takes its new bit from the old C, which the caller supplies.
func ShiftCarry(kind ShiftKind, width int, v uint32) uint32 {
	if kind == ASL || kind == ROL {
		return v >> (8*width - 1) & 1
	}
	return v & 1
}

// CompareBounds assumes an unsigned subtraction in the indicated order.
// A zero threshold on the carry-clear arm is unreachable. Preserve the
// input rather than inventing a value for that edge.
func CompareBounds(src value.Bounds, width int, bound uint32, flag Reg, set bool) value.Bounds {
	limit := value.Mask(width)
	if bound > limit {
		return src
	}
	switch flag {
	case C:
		if set {
			return src.Clamp(bound, limit)
		}
		if bound > 0 {
			return src.Clamp(0, bound-1)
		}
	case ZF:
		if set {
			return value.Exactly(bound)
		}
		if src.Max == bound && bound > 0 {
			src = src.Clamp(0, bound-1)
		}
		if src.Min == bound && bound < limit {
			src = src.Clamp(bound+1, limit)
		}
	}
	return src
}
