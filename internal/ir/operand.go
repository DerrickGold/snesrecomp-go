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

// ImplicitRead describes the memory an operation reads besides its data
// operand. PEI pushes a word that it first reads from the direct page, while
// PEA and PER push a constant. The stack traffic itself is a StackEffect.
func ImplicitRead(raw Op) (s SegRef, width int, ok bool) {
	if op, push := raw.(PushEffectiveAddress); push && op.Seg.Kind == DPIndirect {
		return SegRef{Kind: Direct, Offset: op.Seg.Offset}, 2, true
	}
	return SegRef{}, 0, false
}

// IndirectPointer returns the operand that holds the pointer of an indirect
// access, without the bank byte of a long one. The index of (dp,X) forms the
// pointer's own address. That of (dp),Y and (sr,S),Y is added to its value.
func IndirectPointer(s SegRef) (SegRef, bool) {
	switch s.Kind {
	case DPIndirect, DPIndirectLong:
		return SegRef{Kind: Direct, Offset: s.Offset}, true
	case DPIndirectX:
		x := X
		return SegRef{Kind: Direct, Offset: s.Offset, Index: &x}, true
	case StackRelativeIndirectY:
		return SegRef{Kind: Stack, Offset: s.Offset}, true
	}
	return s, false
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

// IndexedBankRead identifies a fixed displacement through DB. The
// caller must still prove the live index, mapping and absence of aliases.
func IndexedBankRead(raw Op) (Read, bool) {
	r, ok := raw.(Read)
	s := r.Seg
	return r, ok && r.SitePC == 0 && r.SiteParameter == nil && s.Kind == AbsoluteBank &&
		s.Index != nil && (*s.Index == X || *s.Index == Y) && s.Bank == nil && s.AddressParameter == nil &&
		(r.Width == 1 || r.Width == 2) && s.Offset <= 0x10000-uint32(r.Width)
}

func baseWrite(r Reg) BaseChanges {
	return BaseChanges{DataBank: r == DB, DirectPage: r == D, StackPointer: r == S}
}

// BaseChanges covers implicit mapping and register changes that ordinary
// data-operand analysis cannot see. Control edges and calls remain the
// responsibility of the enclosing flow proof. StackPointer means that S was
// replaced. The ordinary traffic through it is a StackEffect.
type BaseChanges struct {
	Barrier, DataBank, DirectPage, StackPointer, Pull, Transfer, NarrowIndex bool
}

func AddressChanges(raw Op) BaseChanges {
	switch v := raw.(type) {
	case BlockMove:
		return BaseChanges{Barrier: true, DataBank: true}
	case Break:
		return BaseChanges{Barrier: true} // whatever its handler does
	case PullReg:
		return BaseChanges{Pull: true, DataBank: v.Reg == DB, DirectPage: v.Reg == D}
	case WriteReg:
		return baseWrite(v.Reg)
	case Transfer:
		c := baseWrite(v.Destination)
		c.Transfer = true
		return c
	}
	change, ok := StatusFacts(raw)
	return BaseChanges{NarrowIndex: ok && change.NarrowsIndex()}
}
