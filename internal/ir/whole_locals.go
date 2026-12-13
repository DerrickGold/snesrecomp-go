package ir

// WholeLocalOp describes one operation in its instruction-local value scope.
// Flush and Load occur before the operation. Other fields can stay in locals.
// An ordinary bus operation observes the complete CPU and can change it.
// The shared ADC/SBC helper reads carry and decimal and replaces only NZCV.
type WholeLocalOp struct {
	Read, Write    ContinuationState
	Load, Flush    ContinuationState
	Bus, SharedALU bool
	RMW            bool // read and write observe real CPU state, final NZ is local
}

type WholeLocalRecord struct {
	Ops    []WholeLocalOp
	Commit ContinuationState // after the last operation, before leaving a region
}

// Packed runs retain the original bus operations, including all address and
// width calculations. Only an already proven physical WRAM access may be
// crossed. The shipping contract makes those accesses unobservable.
func wholeAddress(r Read) bool {
	if r.SitePC != 0 || r.SiteParameter != nil || r.Seg.AddressParameter != nil || (r.Width != 1 && r.Width != 2) {
		return false
	}
	if r.Seg.Kind == WorkRAM {
		// The scalar decision backend can guard an index at runtime.
		// Here the full 16-bit index range must be safe without a guard.
		return decisionRead(r) && (r.Seg.Index == nil || r.Seg.Offset <= 0x20000-0xffff-uint32(r.Width))
	}
	return true
}

func localInstruction(ops []Op, shareALU bool) []WholeLocalOp {
	if _, ok := checkScalarInstruction(ops, true, wholeAddress); !ok {
		return nil
	}
	steps := make([]WholeLocalOp, len(ops))
	for i, raw := range ops {
		e, ok := scalarEffects(raw)
		if !ok || e.modifyMemory {
			return nil
		}
		steps[i] = WholeLocalOp{Read: e.read, Write: e.write, Bus: e.bus, SharedALU: shareALU && e.decimal}
		if !e.bus {
			steps[i].Read |= e.index
		}
	}
	return steps
}

// PlanWholeLocals keeps only segments with a dependency between distinct
// instructions. Split before a possible bus read and after a possible
// bus write, even when the neighboring bus instructions look identical.
// On either side of an opaque instruction the original state is authoritative.
func PlanWholeLocals(instructions [][]Op, shareALU bool) []WholeLocalRecord {
	return planWholeLocals(instructions, shareALU, false)
}

// PlanProofLocals also splits INC/DEC at the last observable bus effect.
// A hook on either access may change every field, including the address
// of the write. Only N and Z are defined after that last observation.
func PlanProofLocals(instructions [][]Op, shareALU bool) []WholeLocalRecord {
	return planWholeLocals(instructions, shareALU, true)
}

func planWholeLocals(instructions [][]Op, shareALU, proofs bool) []WholeLocalRecord {
	out := make([]WholeLocalRecord, len(instructions))
	start := 0
	finish := func(end int) {
		var valid, dirty, prior ContinuationState
		reuse := false
		for i := start; i < end; i++ {
			var written ContinuationState
			for k := range out[i].Ops {
				s := &out[i].Ops[k]
				reuse = reuse || prior&(s.Read|s.Write) != 0
				switch {
				case s.RMW:
					s.Flush = dirty
					dirty, valid, prior = s.Write, s.Write, 0
				case s.Bus:
					s.Flush = dirty
					dirty, valid = 0, 0
				case s.SharedALU:
					// No other state escapes to the arithmetic helper.
					// It supersedes earlier NZV and publishes its own NZCV.
					s.Flush = dirty & s.Read
					dirty &^= s.Write
					valid &^= s.Write
				default:
					s.Load = s.Read &^ valid
					valid |= s.Read | s.Write
					dirty |= s.Write
				}
				written |= s.Write
			}
			prior |= written
		}
		if reuse {
			out[end-1].Commit = dirty
		} else {
			clear(out[start:end])
		}
		start = end
	}
	for i, ops := range instructions {
		steps := localInstruction(ops, shareALU)
		if proofs && len(ops) == 1 {
			if op, ok := ops[0].(IncMem); ok {
				if _, valid := checkScalarInstruction(ops, true, wholeAddress); valid {
					e, _ := scalarEffects(op)
					steps = []WholeLocalOp{{RMW: true, Write: e.write}}
				}
			}
		}
		// Keep instruction-scoped temporaries intact. An observer in the
		// middle stays in the original instruction body.
		for k, s := range steps {
			if !s.Bus {
				continue
			}
			_, read := ops[k].(Read)
			if read && k != 0 || !read && k != len(steps)-1 {
				steps = nil
				break
			}
		}
		if len(steps) == 0 {
			finish(i)
			start = i + 1
			continue
		}
		if steps[0].Bus {
			finish(i)
		}
		out[i].Ops = steps
		if steps[len(steps)-1].Bus {
			finish(i + 1)
		}
	}
	finish(len(instructions))
	return out
}
