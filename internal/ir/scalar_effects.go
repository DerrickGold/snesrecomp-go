package ir

// scalarEffect describes dependencies after the instruction has passed
// SSA, width and addressing checks. Index operands are separate because
// ordinary bus helpers read the real CPU after the locals have been flushed.
// A preflighted WRAM path consumes the index directly instead.
type scalarEffect struct {
	read, write, index                ContinuationState
	bus, decimal, modifyMemory, store bool
}

// Admit only what scalar code can represent. The data flow comes from the
// shared field effects at an unknown mode, so a write that may be narrow
// also depends on the old high byte. Packed P is kept distinct from the live
// NZCV mirrors, and unknown effects are hard boundaries.
func scalarEffects(raw Op) (scalarEffect, bool) {
	var e scalarEffect
	fields, ok := FieldEffects(raw, unknownMode, unknownMode)
	if !ok {
		return e, false
	}
	e.read, e.index, e.write = fields.whole()
	s, _, _, _ := MemoryOperand(raw)
	switch op := raw.(type) {
	case ConstI, ReadParameter, BitTest, ShiftRun, Shift:
		// Operand binding turns a validated immediate into a parameter.
		// Neither reads guest CPU state, including in packed native spans.
	case Read:
		e.bus = s.Kind != WorkRAM
	case Write:
		e.bus, e.store = s.Kind != WorkRAM, true
	case IncMem:
		e.bus, e.modifyMemory = s.Kind != WorkRAM, true
	case ReadReg:
		if op.Reg == P {
			e.read = ChangedP
		}
	case WriteReg:
		ok = decisionReg(op.Reg)
	case IncReg:
		ok = decisionReg(op.Reg)
	case Transfer:
		ok = decisionReg(op.Destination)
		e.read, e.write = e.read|ChangedP, e.write|ChangedP
	case SetFlag:
		ok = decisionFlag(op.Flag)
		e.read, e.write = ChangedP, e.write|ChangedP
	case SetNZ:
		e.read, e.write = ChangedP, e.write|ChangedP
	case Alu:
		f, _ := ALUFacts(op.Kind)
		e.decimal = f.Decimal
	default:
		ok = false
	}
	if !ok {
		return scalarEffect{}, false
	}
	return e, true
}
