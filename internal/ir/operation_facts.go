package ir

import "github.com/DerrickGold/snesrecomp-go/internal/cpu65816/status"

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

// StatusFact shares the CPU's masked update with pre-lowering analyses.
type StatusFact = status.Update

// StatusFacts decodes only masked status updates. A pull of P has an
// unknown mask and cannot be treated as a constant REP or SEP.
func StatusFacts(op Op) (StatusFact, bool) {
	switch v := op.(type) {
	case RepFlags:
		return StatusFact{Mask: v.Mask}, true
	case SepFlags:
		return StatusFact{Mask: v.Mask, Set: true}, true
	}
	return StatusFact{}, false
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
