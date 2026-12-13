package ir

// TunedInstruction retains the first input index so the emitter can keep the
// correct guest PC and decoder metadata without reconstructing instructions.
type TunedInstruction struct {
	First int
	Ops   []Op
}

// TuneBlock takes a straight-line span with no interior entries. Temporaries
// belong to individual instructions. Neither a fused instruction nor a later
// pass may depend on a temporary owned by an adjacent instruction.
func TuneBlock(input [][]Op) []TunedInstruction {
	var state CompactState
	ops := make([][]Op, len(input))
	for i, ins := range input {
		ops[i] = append([]Op(nil), ins...)
		state.specialize(ops[i], true)
	}
	// The proof pass may change the width of a shift write. Liveness works
	// on the resulting operations and can expose another exact match.
	removeOverwrittenNZ(ops, true)

	// The prefix is already reduced. After a replacement only the new seam
	// can match. Every successful rewrite removes an instruction, including
	// when two increments have a net delta of zero. This makes the scan
	// linear without a pass budget or repeated full-block fingerprinting.
	out := make([]TunedInstruction, 0, len(ops))
	for i, ins := range ops {
		if len(ins) == 0 {
			// Keep the entry and canonicalize a fully eliminated instruction.
			ins = nil
		}
		step := TunedInstruction{First: i, Ops: ins}
		for len(out) > 0 {
			last := out[len(out)-1]
			fused, ok := composeRegisters(last.Ops, step.Ops)
			if !ok {
				break
			}
			step = TunedInstruction{First: last.First, Ops: []Op{fused}}
			out = out[:len(out)-1]
		}
		out = append(out, step)
	}
	return out
}
