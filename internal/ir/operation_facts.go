package ir

// ALUFacts describes the original operation, before liveness omissions.
// Consumers that emit a reduced operation must also apply its Omit mask.
// ADC and SBC consume both the carry and the decimal mode bit.
type ALUFact struct {
	Flags            ContinuationState
	CarryIn, Decimal bool
}

func ALUFacts(kind AluKind) (ALUFact, bool) {
	f := ALUFact{Flags: ChangedN | ChangedZ}
	switch kind {
	case Add, Sub:
		f.Flags |= ChangedC | ChangedV
		f.CarryIn, f.Decimal = true, true
	case Compare:
		f.Flags |= ChangedC
	case And, Or, Xor:
	default:
		return ALUFact{}, false
	}
	return f, true
}

// StatusFacts decodes only masked status updates. A pull of P has an
// unknown mask and cannot be treated as a constant REP or SEP.
type StatusFact struct {
	Mask byte
	Set  bool
}

func StatusFacts(op Op) (StatusFact, bool) {
	switch v := op.(type) {
	case RepFlags:
		return StatusFact{Mask: v.Mask}, true
	case SepFlags:
		return StatusFact{Mask: v.Mask, Set: true}, true
	}
	return StatusFact{}, false
}

func (s StatusFact) Apply(p byte) byte {
	if s.Set {
		return p | s.Mask
	}
	return p &^ s.Mask
}
func (s StatusFact) NarrowsIndex() bool { return s.Set && s.Mask&0x10 != 0 }

// Widths applies only M/X. The owner still handles accumulator packing,
// index truncation and any other status effects.
func (s StatusFact) Widths(m, x uint8) (uint8, uint8) {
	p := s.Apply(m<<5 | x<<4)
	return p >> 5 & 1, p >> 4 & 1
}

type speculativeEffects struct {
	Reads, Stores int
	Binary        bool
}

// speculativeBody validates every instruction under the caller's scalar
// policy before summarizing its effects. Address preflight is a separate
// proof. A read-modify-write can never go through the deferred store path.
func (f RoutineFlow) speculativeBody(body [][]Op) (speculativeEffects, bool) {
	var out speculativeEffects
	for _, ins := range body {
		reads, ok := f.scalarInstruction(ins, true)
		if !ok {
			return speculativeEffects{}, false
		}
		out.Reads += reads
		for _, op := range ins {
			e, ok := scalarEffects(op)
			if !ok || e.modifyMemory {
				return speculativeEffects{}, false
			}
			out.Binary = out.Binary || e.decimal
			if e.store {
				out.Stores++
			}
		}
	}
	return out, true
}
