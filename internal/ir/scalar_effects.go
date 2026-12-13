package ir

// scalarEffect describes dependencies after the instruction has passed
// SSA, width and addressing checks. Index operands are separate because
// ordinary bus helpers read the real CPU after the locals have been flushed.
// A preflighted WRAM path consumes the index directly instead.
type scalarEffect struct {
	read, write, index         ContinuationState
	bus, decimal, modifyMemory bool
}

func (e *scalarEffect) address(s SegRef) {
	e.bus = s.Kind != WorkRAM
	if s.Index != nil {
		e.index = changedField(*s.Index)
	}
}

// Keep packed P distinct from the live NZCV mirrors. A narrow write to A
// also depends on the old high byte. Unknown effects are hard boundaries.
func scalarEffects(raw Op) (scalarEffect, bool) {
	const nz = ChangedN | ChangedZ
	var e scalarEffect
	switch op := raw.(type) {
	case ConstI, ReadParameter:
		// Operand binding turns a validated immediate into a parameter.
		// Neither reads guest CPU state, including in packed native spans.
	case Read:
		e.address(op.Seg)
	case Write:
		e.address(op.Seg)
	case ReadReg:
		e.read = changedField(op.Reg)
	case WriteReg:
		if !decisionReg(op.Reg) {
			return e, false
		}
		e.write = changedField(op.Reg)
		if op.Reg == A && op.Width != 2 {
			e.read = ChangedA
		}
	case IncReg:
		if !decisionReg(op.Reg) {
			return e, false
		}
		e.read = changedField(op.Reg)
		e.write = e.read | nz
	case Transfer:
		if !decisionReg(op.Destination) {
			return e, false
		}
		e.read = changedField(op.Source) | ChangedP
		if op.Destination == A {
			e.read |= ChangedA
		}
		e.write = changedField(op.Destination) | ChangedP | nz
	case SetFlag:
		if !decisionFlag(op.Flag) {
			return e, false
		}
		e.read, e.write = ChangedP, changedField(op.Flag)|ChangedP
	case SetNZ:
		e.read, e.write = ChangedP, nz|ChangedP
	case BitTest:
		e.read, e.write = ChangedA, ChangedZ
		if !op.ZOnly {
			e.write |= ChangedN | ChangedV
		}
	case ShiftRun:
		e.read, e.write = ChangedA, ChangedA|nz|ChangedC
	case Shift:
		if op.Kind == ROL || op.Kind == ROR {
			e.read = ChangedC
		}
		e.write = nz | ChangedC
	case IncMem:
		e.address(op.Seg)
		e.modifyMemory = true
		e.write = nz
	case Alu:
		e.write = nz
		switch op.Kind {
		case Add, Sub:
			e.read, e.decimal = ChangedC, true
			e.write |= ChangedC | ChangedV
		case Compare:
			e.write |= ChangedC
		case And, Or, Xor:
		default:
			return scalarEffect{}, false
		}
		if !op.ValidOmissions() {
			return e, false
		}
		e.write &^= op.Omit
	default:
		return e, false
	}
	return e, true
}
