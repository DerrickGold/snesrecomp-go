package ir

// Effects records the barriers relevant to local N/Z liveness. A bus access
// can hand control to the runtime (including MMIO), so optimizations keep
// the guest status observable there.
type Effects struct {
	WritesNZ  bool
	ReadsBus  bool
	WritesBus bool
	Barrier   bool
}

func OperationEffects(op Op) Effects {
	switch effect := op.(type) {
	case SetNZ:
		return Effects{WritesNZ: true}
	case ConstI, ReadParameter, Nop:
		return Effects{}
	case ReadReg:
		return Effects{Barrier: !ordinaryRegister(effect.Reg)}
	case WriteReg:
		return Effects{Barrier: !ordinaryRegister(effect.Reg)}
	case Read, Pull, PullReg:
		return Effects{ReadsBus: true}
	case Push, PushReg:
		return Effects{WritesBus: true}
	case Write:
		switch effect.Seg.Kind {
		case Direct, AbsoluteBank, Long, Stack:
			return Effects{WritesBus: true}
		default:
			return Effects{ReadsBus: true, WritesBus: true}
		}
	case IncMem, BitSetMem, BitClearMem, PushEffectiveAddress, BlockMove:
		return Effects{ReadsBus: true, WritesBus: true}
	default:
		// Until an effect has a precise description it can observe N/Z.
		return Effects{Barrier: true}
	}
}

// RegisterEffect describes implicit A/X/Y dependencies relevant to width
// propagation, forwarding and N/Z liveness. An accepted operation cannot
// call the bus, consume N/Z or change M, X, D or DB. It may still update
// other flags, so only an explicit SetNZ can be deleted by liveness.
type RegisterEffect struct {
	Source, Destination Reg
	FullNZ              bool // replaces both the N/Z mirrors and the corresponding bits of P
}

// ReplacesPackedNZ reports a scalar operation that writes N and Z into the
// packed P byte together with the live mirrors. Arithmetic, compares, shifts
// and increments update the mirrors alone and leave the old packed bits
// visible. Pulls and status operations are stack and status effects.
func ReplacesPackedNZ(raw Op) bool {
	switch raw.(type) {
	case SetNZ, Transfer:
		return true
	}
	return false
}

// IsGeneralRegister identifies the accumulator and the two index registers.
func IsGeneralRegister(reg Reg) bool { return reg == A || reg == X || reg == Y }

// LocalRegisterEffect deliberately rejects unknown operations, status and
// stack transfers, and malformed composites. The destination is always a
// dependency too, since narrow accumulator writes can preserve its high byte.
func LocalRegisterEffect(operation Op) (RegisterEffect, bool) {
	switch op := operation.(type) {
	case IncReg:
		return RegisterEffect{Source: op.Reg, Destination: op.Reg}, validIncrement(op)
	case ShiftRun:
		return RegisterEffect{Source: A, Destination: A}, validShiftRun(op)
	case Shift:
		return RegisterEffect{}, (op.Width == 1 || op.Width == 2) &&
			(op.Kind == ASL || op.Kind == LSR || op.Kind == ROL || op.Kind == ROR)
	case Alu:
		_, ok := ALUFacts(op.Kind)
		return RegisterEffect{}, ok && (op.Width == 1 || op.Width == 2)
	case Transfer:
		return RegisterEffect{Source: op.Source, Destination: op.Destination, FullNZ: ReplacesPackedNZ(op)}, IsGeneralRegister(op.Source) && IsGeneralRegister(op.Destination)
	}
	return RegisterEffect{}, false
}

func ordinaryRegister(reg Reg) bool {
	switch reg {
	case A, B, X, Y, S, D, DB, PB:
		return true
	}
	return false
}

// RemoveOverwrittenNZ works within one straight-line block. It keeps its
// input operations available to callers and keeps N/Z live at block exit.
func RemoveOverwrittenNZ(instructions [][]Op) {
	removeOverwrittenNZ(instructions, false)
}

func removeOverwrittenNZ(instructions [][]Op, composed bool) {
	live := true
	for i := len(instructions) - 1; i >= 0; i-- {
		ops := instructions[i]
		for j := len(ops) - 1; j >= 0; j-- {
			if composed {
				if reg, ok := LocalRegisterEffect(ops[j]); ok {
					// Shift, IncReg and arithmetic can update the mirrors
					// while leaving the old packed P bits visible.
					if reg.FullNZ {
						live = false
					}
					continue
				}
			}
			effect := OperationEffects(ops[j])
			if effect.WritesNZ {
				if !live {
					kept := make([]Op, 0, len(ops)-1)
					kept = append(kept, ops[:j]...)
					ops = append(kept, ops[j+1:]...)
				}
				live = false
			} else if effect.ReadsBus || effect.WritesBus || effect.Barrier {
				live = true
			}
		}
		instructions[i] = ops
	}
}
