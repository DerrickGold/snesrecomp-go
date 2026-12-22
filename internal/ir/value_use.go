package ir

// ValueUse is one SSA temporary that an operation consumes. Only the low
// Width bytes affect the result, so the caller may pass a value whose higher
// bytes differ. Width is zero if a live mode selects it, or if the operation
// has no width rule. A caller without that mode must keep the whole value.
type ValueUse struct {
	Value Value
	Width int
}

// ValueUses lists the consumed temporaries in operand order, with repeats.
// Registers, flags and memory read by the operation are not temporaries.
// An unknown operation is rejected, and so is a composite that owns the value
// scope of its body.
func ValueUses(raw Op) ([]ValueUse, bool) {
	use := func(width int, values ...Value) ([]ValueUse, bool) {
		if width < 0 || width > 2 {
			width = 0
		}
		uses := make([]ValueUse, len(values))
		for i, v := range values {
			uses[i] = ValueUse{v, width}
		}
		return uses, true
	}
	switch op := raw.(type) {
	case Alu:
		return use(op.Width, op.LHS, op.RHS)
	case Shift:
		return use(op.Width, op.Src)
	case BitTest:
		return use(op.Width, op.Operand)
	case SetNZ:
		return use(op.Width, op.Src)
	case Write:
		return use(op.Width, op.Src)
	case Push:
		return use(op.Width, op.Src)
	case WriteReg:
		// The zero fact of a live or unsupported destination has no width.
		w, _ := WriteFacts(op.Reg, op.Width, unknownMode, unknownMode)
		return use(w.Width, op.Src)
	case Read, DSP1ProjectionRead, ConstI, ReadParameter, ReadReg, Pull,
		IncReg, ShiftRun, Transfer, ExchangeAccumulatorBytes, PushReg, PullReg,
		IncMem, BitSetMem, BitClearMem, BlockMove, PushEffectiveAddress,
		SetFlag, RepFlags, SepFlags, ExchangeCarryEmulation,
		CondBranch, Goto, IndirectGoto, Call, Return, Break, Stop, Nop:
		return nil, true
	}
	return nil, false
}
