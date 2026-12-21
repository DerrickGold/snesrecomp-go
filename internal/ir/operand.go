package ir

// MemoryOperand describes the explicit data operand. It excludes implicit
// reads and writes (stack, calls, pointer fetches and block moves). Absence
// of a data operand does not imply absence of observable effects.
func MemoryOperand(raw Op) (s SegRef, width int, read, write bool) {
	switch v := raw.(type) {
	case Read:
		return v.Seg, v.Width, true, false
	case Write:
		return v.Seg, v.Width, false, true
	case IncMem:
		return v.Seg, v.Width, true, true
	case BitSetMem:
		return v.Seg, v.Width, true, true
	case BitClearMem:
		return v.Seg, v.Width, true, true
	}
	return
}

// IndexDelta is a local update only. The caller must prove that all
// other definitions and all paths around the cycle preserve the index.
func IndexDelta(op Op, r Reg) (int, bool) {
	return boundedIndexDelta(op, r, maxIncrementDelta)
}

// A counted loop can represent a larger stride than the scalar fusion backend.
func boundedIndexDelta(op Op, r Reg, limit int) (int, bool) {
	inc, ok := op.(IncReg)
	if !ok || inc.Reg != r || (r != X && r != Y) || inc.Delta < -limit || inc.Delta > limit {
		return 0, false
	}
	return inc.Delta, true
}

// DisjointBytes proves that two contiguous byte ranges in one address
// space have no dependency. The caller proves the same physical base and
// rules out address wrapping. Unknown widths always block the proof.
func DisjointBytes(a uint32, aw int, b uint32, bw int) bool {
	if aw <= 0 || bw <= 0 {
		return false
	}
	if a < b {
		return uint64(aw) <= uint64(b-a)
	}
	return uint64(bw) <= uint64(a-b)
}

// A relative offset alone says nothing about two different views of WRAM.
// The caller of this proof must have already established stable mapping,
// no implicit accesses, and no observers on the original memory operations.
func independentStore(a SegRef, aw int, b SegRef, bw int) bool {
	return a.Kind == b.Kind && a.Index == nil && b.Index == nil && a.Bank == nil && b.Bank == nil &&
		a.AddressParameter == nil && b.AddressParameter == nil && DisjointBytes(a.Offset, aw, b.Offset, bw)
}
