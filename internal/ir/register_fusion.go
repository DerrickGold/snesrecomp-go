package ir

// ShiftRun replaces repeated accumulator ASL or LSR operations. Width is the
// decoded ALU width. WriteWidth describes the live accumulator write contract,
// which can differ when a body is used by more than one M/X variant.
type ShiftRun struct {
	Kind              ShiftKind
	Width, WriteWidth int
	Count             int
}

const MaxRegisterFusion = 4

// FuseRegisterRun accepts complete instructions within one straight-line
// block. The operations have no observers between instructions. It preserves
// the final flags and both bytes of every architectural register.
func FuseRegisterRun(instructions [][]Op) (Op, bool) {
	if len(instructions) < 2 || len(instructions) > MaxRegisterFusion {
		return nil, false
	}
	// Use the same matcher as the early pass. A native-only catalog
	// request is still limited to four input instructions.
	left := instructions[0]
	for _, next := range instructions[1:] {
		merged, ok := composeRegisters(left, next)
		if !ok {
			return nil, false
		}
		left = []Op{merged}
	}
	return left[0], true
}

func accumulatorShift(ops []Op) (ShiftRun, bool) {
	if len(ops) != 3 {
		return ShiftRun{}, false
	}
	read, readOK := ops[0].(ReadReg)
	step, stepOK := ops[1].(Shift)
	write, writeOK := ops[2].(WriteReg)
	if !readOK || !stepOK || !writeOK || read.Reg != A || write.Reg != A ||
		step.Src != read.Out || write.Src != step.Out ||
		(step.Kind != ASL && step.Kind != LSR) ||
		(step.Width != 1 && step.Width != 2) || write.Width < 0 || write.Width > 2 {
		return ShiftRun{}, false
	}
	return ShiftRun{Kind: step.Kind, Width: step.Width, WriteWidth: write.Width}, true
}

// A live narrow write can preserve the high byte even on a decoded word
// shift. The current backend's fill mask is defined for up to eight steps.
// Keep this separate from the legacy native macro search depth.
const (
	maxShiftCount     = 8
	maxIncrementDelta = 8
)

func composeRegisters(left, right []Op) (Op, bool) {
	if len(left) == 1 && len(right) == 1 {
		if a, ok := left[0].(IncReg); ok {
			b, ok := right[0].(IncReg)
			if !ok || a.Reg != b.Reg || !validIncrement(a) || !validIncrement(b) {
				return nil, false
			}
			a.Delta += b.Delta
			// A cancelling pair still updates flags and obeys live M/X.
			if !validIncrement(a) {
				return nil, false
			}
			return a, true
		}
	}
	a, ok := asShiftRun(left)
	if !ok {
		return nil, false
	}
	b, ok := asShiftRun(right)
	if !ok || a.Kind != b.Kind || a.Width != b.Width || a.WriteWidth != b.WriteWidth || a.Count+b.Count > maxShiftCount {
		return nil, false
	}
	a.Count += b.Count
	return a, true
}

func validIncrement(step IncReg) bool {
	return IsGeneralRegister(step.Reg) && step.Delta >= -maxIncrementDelta && step.Delta <= maxIncrementDelta
}

func validShiftRun(s ShiftRun) bool {
	return (s.Kind == ASL || s.Kind == LSR) && (s.Width == 1 || s.Width == 2) && s.WriteWidth >= 0 && s.WriteWidth <= 2 && s.Count >= 2 && s.Count <= maxShiftCount
}

func asShiftRun(ops []Op) (ShiftRun, bool) {
	if len(ops) == 1 {
		s, ok := ops[0].(ShiftRun)
		return s, ok && validShiftRun(s)
	}
	s, ok := accumulatorShift(ops)
	s.Count = 1
	return s, ok
}
