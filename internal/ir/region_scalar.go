package ir

// RegionEffect covers one instruction after proving every bus access will
// either touch ordinary unobserved WRAM or exit before the access.
// Uses and Defs separate the packed P bits from the N/Z/C/V mirrors.
type RegionEffect struct {
	M, NextM         uint8
	Uses, Defs       ContinuationState
	Writes, Stores   int
	Decimal, CheckDB bool
	Stack            RegisterStack
}

// A failed address check does not observe any speculative state. Guard the
// pointer as well as its referent for (dp),Y. Only banks $7e and $7f
// are unconditional WRAM for a long read. Keep site-sensitive reads out.
func regionAddress(r Read) bool {
	if r.Seg.Kind == Long {
		if r.Seg.Bank == nil || r.Seg.Offset >= 0x10000 {
			return false
		}
		if _, ok := FullWorkRAMBank(*r.Seg.Bank); !ok {
			return false
		}
		r.Seg.Kind = WorkRAM
		r.Seg.Bank = nil
	}
	if r.Seg.Kind == WorkRAM {
		return decisionRead(r)
	}
	if r.Seg.Kind == DPIndirect {
		if r.Seg.Index != nil && *r.Seg.Index != Y {
			return false
		}
		r.Seg.Kind = Direct
	}
	return decisionRead(r) && r.Seg.Offset <= 0x2000-uint32(r.Width)
}

func regionEffects(op Op) (ContinuationState, ContinuationState) {
	switch v := op.(type) {
	case Read, Write, IncMem:
		e, _ := scalarEffects(op)
		return e.index, e.write
	case ExchangeAccumulatorBytes, Nop:
		e, _ := FieldEffects(op, unknownMode, unknownMode)
		read, _, write := e.whole()
		return read, write
	case RepFlags, SepFlags:
		// REP/SEP first rebuild P from the live mirrors. Region lowering
		// accepts only M changes, and requires the original M at each exit.
		return ChangedN | ChangedZ | ChangedC | ChangedV, statePN | statePZ | statePC | statePV
	case PushReg, PullReg:
		p, _ := CallStackOp([]Op{v})
		read, write := p.effects()
		if p.Pull {
			return read &^ ChangedP, (write &^ ChangedP) | statePN | statePZ
		}
		return read, write
	}
	return liveEffects(op)
}

// CPUFields projects the packed bit dependencies to the byte the generated
// code must actually load or commit.
func CPUFields(mask ContinuationState) ContinuationState {
	if mask&(statePN|statePZ|statePC|statePV) != 0 {
		mask |= ChangedP
	}
	return mask & (ChangedA | ChangedX | ChangedY | ChangedP | ChangedN | ChangedZ | ChangedC | ChangedV)
}

type regionAccessPolicy uint8

const (
	rollbackAccess regionAccessPolicy = iota
	traversalAccess
	memoryAccess
)

func RegionInstruction(ins []Op, m, x uint8) (RegionEffect, bool) {
	return regionInstruction(ins, m, x, rollbackAccess)
}

// TraversalInstruction is only for plans with a subsequent whole-iteration
// address proof. It never admits a high store or an indirect mapper access.
func TraversalInstruction(ins []Op, m, x uint8) (RegionEffect, bool) {
	return regionInstruction(ins, m, x, traversalAccess)
}

func traversalRead(r Read) bool {
	if regionAddress(r) {
		return true
	}
	s := r.Seg
	if s.Kind != AbsoluteBank && s.Kind != Long || s.Offset < 0x8000 || s.Offset > 0x10000-uint32(r.Width) ||
		(s.Kind == Long) != (s.Bank != nil) {
		return false
	}
	r.Seg.Kind, r.Seg.Offset, r.Seg.Bank = AbsoluteBank, 0, nil
	return decisionRead(r)
}

// MemoryInstruction admits only the address forms the complete loop
// planner knows how to preflight. Unlike RegionInstruction, it must never
// be used with an undo log. The planner must prove every read and store.
func MemoryInstruction(ins []Op, m, x uint8) (RegionEffect, bool) {
	return regionInstruction(ins, m, x, memoryAccess)
}

func memoryAddress(r Read) bool {
	s := r.Seg
	switch s.Kind {
	case DPIndirect, DPIndirectLong:
		if s.Offset > 255 || s.Index != nil && *s.Index != Y {
			return false
		}
	case AbsoluteBank:
		if s.Offset > 0xffff {
			return false
		}
	case Long:
		if s.Bank == nil || s.Offset > 0xffff {
			return false
		}
		r.Seg.Bank = nil
	default:
		return decisionRead(r)
	}
	r.Seg.Kind, r.Seg.Offset = AbsoluteBank, 0
	return decisionRead(r)
}

func regionInstruction(ins []Op, m, x uint8, policy regionAccessPolicy) (RegionEffect, bool) {
	traversal := policy != rollbackAccess
	addr := regionAddress
	switch policy {
	case traversalAccess:
		addr = traversalRead
	case memoryAccess:
		addr = memoryAddress
	}
	e := RegionEffect{M: m, NextM: m}
	if m > 1 || x > 1 {
		return e, false
	}
	if p, ok := CallStackOp(ins); ok {
		if p.Width != RegisterWidth(p.Reg, m, x) {
			return e, false
		}
		e.Stack = p
	} else if _, ok := checkScalarInstruction(ins, true, addr); !ok {
		if len(ins) != 1 {
			return e, false
		}
		if change, ok := StatusFacts(ins[0]); ok {
			// Only M may change. SEP can also name an X that is set already.
			redundantX := traversal && x == 1 && change.Set && change.Mask == 0x30
			if change.Mask != 0x20 && !redundantX || x != 0 && !traversal {
				return e, false
			}
			e.NextM, _ = change.Widths(m, x)
		} else {
			switch ins[0].(type) {
			case ExchangeAccumulatorBytes, Nop:
			default:
				return e, false
			}
		}
	}
	for _, op := range ins {
		if traversal {
			if w, ok := op.(WriteReg); ok && (w.Reg == X || w.Reg == Y) && w.Width == 2 && x == 1 {
				return e, false
			}
		}
		use, def := regionEffects(op)
		e.Uses |= use &^ e.Defs
		e.Defs |= def
		e.Writes += fieldCount(CPUFields(def))
		seg, width, _, write := MemoryOperand(op)
		if write {
			// The small rollback log encodes only low WRAM stores.
			if policy != memoryAccess && (seg.Kind == Long || seg.Offset > 0x2000-uint32(width)) {
				return e, false
			}
			e.Stores++
		}
		if v, ok := op.(Alu); ok {
			f, _ := ALUFacts(v.Kind)
			e.Decimal = e.Decimal || f.Decimal
		}
		if seg.Kind == AbsoluteBank || seg.Kind == DPIndirect {
			e.CheckDB = true
		}
	}
	return e, true
}

func fieldCount(bits ContinuationState) int {
	n := 0
	for bits != 0 {
		bits &= bits - 1
		n++
	}
	return n
}

// RegionStep is called only with instructions admitted by RegionInstruction.
// Stack, memory and address effects always survive this rewrite.
func RegionStep(ins []Op, live ContinuationState) StateRewrite {
	if _, ok := CallStackOp(ins); ok {
		return StateRewrite{Ops: ins}
	}
	if len(ins) == 1 {
		switch ins[0].(type) {
		case ExchangeAccumulatorBytes, Nop, RepFlags, SepFlags:
			return StateRewrite{Ops: ins}
		}
	}
	s, _ := pruneWithEffects(ins, live, false, regionEffects)
	return s
}

// RegionFlagUse validates the terminal and exposes its mirror dependency.
func RegionFlagUse(b CondBranch) (ContinuationState, bool) {
	return changedField(b.Flag), decisionFlag(b.Flag) && (b.TakeIf == 0 || b.TakeIf == 1)
}

// RegionIndexWrites uses the same effect contract as region liveness.
// The input has already passed RegionInstruction, then dead definitions
// may have been removed from the operation stream.
func RegionIndexWrites(op Op) ContinuationState {
	_, def := regionEffects(op)
	return def & (ChangedX | ChangedY)
}

// LookupInstruction checks the same instruction-local value definitions
// and operations as scalar lowering. The lookup planner then proves each
// dynamic address and width across the complete graph.
func LookupInstruction(ins []Op) bool {
	if len(ins) == 1 {
		switch ins[0].(type) {
		case RepFlags, SepFlags, ExchangeAccumulatorBytes, Nop:
			return true
		}
	}
	_, ok := checkScalarInstruction(ins, true, func(r Read) bool {
		s := r.Seg
		if s.Kind != Direct && s.Kind != DPIndirect && s.Kind != AbsoluteBank {
			return false
		}
		if s.Kind == Direct || s.Kind == DPIndirect {
			if s.Offset > 255 {
				return false
			}
		} else if s.Offset > 0xffff {
			return false
		}
		r.Seg.Kind, r.Seg.Offset = AbsoluteBank, 0
		return decisionRead(r)
	})
	return ok
}
