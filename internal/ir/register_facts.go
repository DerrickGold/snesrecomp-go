package ir

// AccumulatorWidth and IndexWidth turn an established mode bit into bytes.
// They are the only place where a width is computed from M or X.
func AccumulatorWidth(m uint8) int { return 2 - int(m) }
func IndexWidth(x uint8) int       { return 2 - int(x) }

// RegisterWidth resolves the live width of a general register. The caller
// must have established the mode bit that governs it at this instruction.
func RegisterWidth(r Reg, m, x uint8) int {
	if r == A {
		return AccumulatorWidth(m)
	}
	return IndexWidth(x)
}

// RegisterWrite describes which bytes of a register an update replaces.
// An 8-bit accumulator write keeps B. An 8-bit index write clears the high
// byte instead, so the result there is always the whole register.
type RegisterWrite struct {
	Reg       Reg
	Width     int // bytes delivered by the operation
	KeepsHigh bool
}

// WriteFacts resolves an explicit width, or the live one if width is zero.
// A live width that is not established is rejected, never taken as a word.
func WriteFacts(r Reg, width int, m, x uint8) (RegisterWrite, bool) {
	if width < 0 || width > 2 {
		return RegisterWrite{}, false
	}
	switch r {
	case A, X, Y:
		if width == 0 {
			width = RegisterWidth(r, m, x)
			if width < 1 {
				return RegisterWrite{}, false
			}
		}
	case S, D:
		width = 2
	case DB:
		width = 1
	default:
		return RegisterWrite{}, false
	}
	return RegisterWrite{Reg: r, Width: width, KeepsHigh: r == A && width == 1}, true
}

// Covers reports that this write replaces every byte an earlier write to the
// same register delivered. The earlier one is then dead unless something
// read the register in between.
func (w RegisterWrite) Covers(earlier RegisterWrite) bool {
	return w.Reg == earlier.Reg && (!w.KeepsHigh || earlier.KeepsHigh)
}

// TransferFact adds the source of a register transfer. The destination
// width alone selects the source bytes: TAX with a wide X reads B even when
// M is set. TCD, TCS, TDC and TSC are full words in every mode.
type TransferFact struct {
	RegisterWrite
	Source Reg
}

func TransferFacts(op Transfer, m, x uint8) (TransferFact, bool) {
	switch op.Source {
	case A, X, Y, S, D:
	default:
		return TransferFact{}, false
	}
	width := 0
	if op.Destination == A && (op.Source == S || op.Source == D) {
		width = 2
	}
	w, ok := WriteFacts(op.Destination, width, m, x)
	if !ok || op.Destination == DB {
		return TransferFact{}, false
	}
	return TransferFact{w, op.Source}, true
}

// FieldSet names the scalar state that code can hold in locals. Unlike
// ContinuationState it separates the two accumulator bytes, so a narrow
// write is a definition of one byte and not a read of the other one.
type FieldSet uint16

const (
	FieldA FieldSet = 1 << iota // low accumulator byte
	FieldB                      // high accumulator byte, in either mode
	FieldX
	FieldY
	FieldN
	FieldZ
	FieldC
	FieldV
	FieldAccumulator = FieldA | FieldB
	FieldNZ          = FieldN | FieldZ
	FieldFlags       = FieldNZ | FieldC | FieldV
)

// unknownMode stands for a live width the caller has not established.
const unknownMode = 2

// RegisterFields returns the bytes that hold a register at these widths. An
// unknown accumulator width names both bytes. Registers and flags without a
// scalar field, such as D and the decimal flag, are empty.
func RegisterFields(r Reg, m uint8) FieldSet {
	switch r {
	case A:
		if m == 1 {
			return FieldA
		}
		return FieldAccumulator
	case B:
		return FieldB
	case X:
		return FieldX
	case Y:
		return FieldY
	case N:
		return FieldN
	case ZF:
		return FieldZ
	case C:
		return FieldC
	case V:
		return FieldV
	}
	return 0
}

// AddressFields returns the index an operand reads, including the index
// that only the addressing mode implies.
func AddressFields(s SegRef) FieldSet {
	switch s.Kind {
	case DPIndirectX, AbsoluteIndirectX:
		return FieldX
	case StackRelativeIndirectY:
		return FieldY
	}
	if s.Index != nil {
		return RegisterFields(*s.Index, unknownMode)
	}
	return 0
}

// StatusFields returns the arithmetic flags in a mask of packed P.
func StatusFields(mask byte) (s FieldSet) {
	for _, f := range [...]struct {
		bit   byte
		field FieldSet
	}{{0x80, FieldN}, {0x40, FieldV}, {0x02, FieldZ}, {0x01, FieldC}} {
		if mask&f.bit != 0 {
			s |= f.field
		}
	}
	return s
}

// FieldEffect is the scalar data flow of one operation. Def lists the bytes
// certainly replaced and Maybe those replaced only at one of two unknown
// widths. Address is the part of Use that only forms a memory address.
type FieldEffect struct {
	Use, Address, Def, Maybe FieldSet
}

// FieldEffects describes the original operation. It does not describe memory,
// the stack, D, DB, packed P or an observer, and callers must reject whatever
// they cannot represent of those. Pass a mode above one if it is unknown.
func FieldEffects(raw Op, m, x uint8) (FieldEffect, bool) {
	var e FieldEffect
	// A write to A at an unknown width leaves B in doubt.
	accumulator := func(width int) {
		switch {
		case width == 1 || width == 0 && m == 1:
			e.Def |= FieldA
		case width == 2 || m == 0:
			e.Def |= FieldAccumulator
		default:
			e.Def, e.Maybe = e.Def|FieldA, e.Maybe|FieldB
		}
	}
	write := func(r Reg, width int) {
		if r == A {
			accumulator(width)
		} else {
			e.Def |= RegisterFields(r, m)
		}
	}
	operand := func(width int) FieldSet {
		if width == 1 {
			return FieldA
		}
		return FieldAccumulator
	}
	if s, _, read, write := MemoryOperand(raw); read || write {
		e.Address = AddressFields(s)
		e.Use = e.Address
	}
	switch op := raw.(type) {
	case Nop, ConstI, ReadParameter, Goto, Break, Read, Write, Call, Return, PushEffectiveAddress:
	case ReadReg:
		e.Use = RegisterFields(op.Reg, m)
	case WriteReg:
		write(op.Reg, op.Width)
	case Alu:
		f, ok := ALUFacts(op.Kind)
		if !ok || !op.ValidOmissions() {
			return FieldEffect{}, false
		}
		if f.CarryIn {
			e.Use = FieldC
		}
		e.Def = flagFields(f.Flags &^ op.Omit)
	case Shift:
		if op.Kind == ROL || op.Kind == ROR {
			e.Use = FieldC
		}
		e.Def = FieldNZ | FieldC
	case ShiftRun:
		e.Use = operand(op.Width)
		accumulator(op.WriteWidth)
		e.Def |= FieldNZ | FieldC
	case IncReg:
		e.Use = RegisterFields(op.Reg, m)
		write(op.Reg, 0)
		e.Def |= FieldNZ
	case IncMem:
		e.Def = FieldNZ
	case BitTest:
		e.Use, e.Def = operand(op.Width), FieldZ
		if !op.ZOnly {
			e.Def = FieldNZ | FieldV
		}
	case BitSetMem:
		e.Use, e.Def = e.Use|operand(op.Width), FieldZ
	case BitClearMem:
		e.Use, e.Def = e.Use|operand(op.Width), FieldZ
	case SetFlag:
		if op.Flag == M || op.Flag == XF {
			return FieldEffect{}, false
		}
		e.Def = RegisterFields(op.Flag, m)
	case SetNZ:
		e.Def = FieldNZ
	case RepFlags, SepFlags:
		change, _ := StatusFacts(op)
		e.Def = StatusFields(change.Mask)
		if change.NarrowsIndex() && x != 1 {
			// Discarding the high bytes keeps the low ones.
			e.Use |= FieldX | FieldY
			e.Maybe |= FieldX | FieldY
			if x == 0 {
				e.Def |= FieldX | FieldY
			}
		}
	case ExchangeAccumulatorBytes:
		e.Use, e.Def = FieldAccumulator, FieldAccumulator|FieldNZ
	case PushReg:
		switch op.Reg {
		case P:
			e.Use = FieldFlags
		case A, X, Y:
			e.Use = RegisterFields(op.Reg, stackMode(op.StaticM, m))
		case DB, PB, D:
		default:
			return FieldEffect{}, false
		}
	case PullReg:
		switch op.Reg {
		case P:
			// The restored X flag can clear both index high bytes, as SEP
			// does. The low bytes stay, and the new widths are the caller's.
			e.Def = FieldFlags
			e.Maybe |= FieldX | FieldY
		case A, X, Y:
			m = stackMode(op.StaticM, m)
			write(op.Reg, 0)
			e.Def |= FieldNZ
		case DB, D:
			e.Def = FieldNZ
		default:
			return FieldEffect{}, false
		}
	case Transfer:
		mode := func(v uint8) uint8 { return min(v, unknownMode) }
		return transferFields(op, mode(m), mode(x))
	case BlockMove:
		e.Use = FieldAccumulator | FieldX | FieldY
		e.Def = e.Use
	case CondBranch:
		e.Use = RegisterFields(op.Flag, m)
	case IndirectGoto:
		if op.Seg.Kind == AbsoluteIndirectX {
			e.Use = FieldX
		}
	default:
		return FieldEffect{}, false
	}
	e.Maybe |= e.Def
	return e, true
}

// A push or pull may carry its own established mode.
func stackMode(static *uint8, live uint8) uint8 {
	if static != nil {
		return *static
	}
	return live
}

// transferFields joins both widths of an unknown mode.
func transferFields(op Transfer, m, x uint8) (FieldEffect, bool) {
	if m == unknownMode || x == unknownMode {
		var out FieldEffect
		for i := range uint8(2) {
			nm, nx := m, x
			if m == unknownMode {
				nm = i
			} else {
				nx = i
			}
			e, ok := transferFields(op, nm, nx)
			if !ok {
				return FieldEffect{}, false
			}
			if i == 0 {
				out = e
			}
			out.Use, out.Def, out.Maybe = out.Use|e.Use, out.Def&e.Def, out.Maybe|e.Maybe
		}
		return out, true
	}
	t, ok := TransferFacts(op, m, x)
	if !ok {
		return FieldEffect{}, false
	}
	var e FieldEffect
	// The destination width selects how much of A a transfer reads.
	e.Use = RegisterFields(op.Source, uint8(2-t.Width))
	if op.Destination != S {
		e.Def = FieldNZ
	}
	e.Def |= RegisterFields(op.Destination, uint8(2-t.Width))
	e.Maybe = e.Def
	return e, true
}

func flagFields(c ContinuationState) (s FieldSet) {
	for _, r := range [...]Reg{N, ZF, C, V} {
		if c.Has(r) {
			s |= RegisterFields(r, unknownMode)
		}
	}
	return s
}

// whole projects the bytes to complete registers. A write that may keep one
// accumulator byte depends on the previous value of the register.
func (e FieldEffect) whole() (read, index, write ContinuationState) {
	fields := func(s FieldSet) (c ContinuationState) {
		for _, r := range [...]Reg{A, X, Y, N, ZF, C, V} {
			if s&RegisterFields(r, unknownMode) != 0 {
				c |= changedField(r)
			}
		}
		return c
	}
	read, index, write = fields(e.Use&^e.Address), fields(e.Address), fields(e.Maybe)
	if write.Has(A) && e.Def&FieldAccumulator != FieldAccumulator {
		read |= ChangedA
	}
	// A register that is replaced on some paths only still holds its old value.
	read |= fields(e.Maybe &^ e.Def)
	return read, index, write
}
