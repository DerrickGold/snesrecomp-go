package ir

// RegionSavings counts eliminated state operations, before C optimization.
type RegionSavings struct {
	Reads, Writes, NZ int
}

// CollapseRegionState rewrites a canonical, straight-line template with unique
// SSA values. The input remains available to the original emission path.
// A memory operation may trap or run arbitrary guest hooks. It observes all
// prior writes, and invalidates every register and flag fact.
func CollapseRegionState(ops []Op) ([]Op, RegionSavings) {
	return collapseRegionState(ops, false)
}

// CollapseComposedRegionState additionally tracks implicit register effects
// through the operations produced by TuneBlock.
func CollapseComposedRegionState(ops []Op) ([]Op, RegionSavings) {
	return collapseRegionState(ops, true)
}

func collapseRegionState(ops []Op, composed bool) ([]Op, RegionSavings) {
	var saved RegionSavings
	// A read yields the whole word. Only forward a potentially truncated
	// write into uses that consume the low byte exclusively.
	full := make(map[Value]bool)
	require := func(v Value, width int) {
		if width != 1 {
			full[v] = true
		}
	}
	for _, raw := range ops {
		switch op := raw.(type) {
		case Alu:
			require(op.LHS, op.Width)
			require(op.RHS, op.Width)
		case Shift:
			require(op.Src, op.Width)
		case BitTest:
			require(op.Operand, op.Width)
		case SetNZ:
			require(op.Src, op.Width)
		case WriteReg:
			if IsGeneralRegister(op.Reg) {
				require(op.Src, op.Width)
			} else {
				full[op.Src] = true
			}
		case Write:
			require(op.Src, op.Width)
		case Nop, ReadParameter, ConstI, ReadReg, Read, IncReg, ShiftRun, SetFlag, Transfer:
		default:
			return ops, RegionSavings{}
		}
	}
	// Keep only an unobserved write as a candidate. A register-only
	// operation invalidates the registers it touches. Memory and unknown
	// effects still invalidate every candidate.
	pending := make(map[Reg]int)
	alias := make(map[Value]Value)
	source := func(v Value) Value {
		if other, ok := alias[v]; ok {
			return other
		}
		return v
	}
	result := make([]Op, 0, len(ops))
	lastNZ := -1
	fence := func() { clear(pending); lastNZ = -1 }
	for _, raw := range ops {
		switch op := raw.(type) {
		case WriteReg:
			op.Src = source(op.Src)
			raw = op
			if !IsGeneralRegister(op.Reg) {
				fence()
				break
			}
			if i, ok := pending[op.Reg]; ok {
				prior := result[i].(WriteReg)
				// A narrow write preserves B. A second live-width write
				// preserves B exactly when the first one did (M unchanged).
				if op.Reg != A || op.Width == 2 || prior.Width == 1 || (op.Width == 0 && prior.Width == 0) {
					result[i] = nil
					saved.Writes++
				}
			}
			pending[op.Reg] = len(result)
		case ReadReg:
			if !IsGeneralRegister(op.Reg) {
				fence()
				break
			}
			if i, ok := pending[op.Reg]; ok {
				prior := result[i].(WriteReg)
				if prior.Width == 2 || !full[op.Out] {
					alias[op.Out] = prior.Src
					saved.Reads++
					continue
				}
				delete(pending, op.Reg)
			}
		case Alu:
			op.LHS, op.RHS = source(op.LHS), source(op.RHS)
			raw = op
		case Shift:
			op.Src = source(op.Src)
			raw = op
		case BitTest:
			// BIT reads A implicitly. The immediate form writes only Z.
			op.Operand = source(op.Operand)
			raw = op
			delete(pending, A)
			lastNZ = -1
		case SetNZ:
			// ALU and Shift can replace the N/Z mirrors but do not read
			// them or P. A later explicit SetNZ overwrites both forms.
			if lastNZ >= 0 {
				result[lastNZ] = nil
				saved.NZ++
			}
			op.Src = source(op.Src)
			raw = op
			lastNZ = len(result)
		case Write:
			op.Src = source(op.Src)
			raw = op
			fence()
		case Nop, ReadParameter, ConstI:
		default:
			if reg, ok := LocalRegisterEffect(raw); composed && ok {
				delete(pending, reg.Source)
				delete(pending, reg.Destination)
				if reg.FullNZ {
					if lastNZ >= 0 {
						result[lastNZ] = nil
						saved.NZ++
					}
					lastNZ = -1
				}
			} else {
				fence()
			}
		}
		result = append(result, raw)
	}
	kept := result[:0]
	for _, op := range result {
		if op != nil {
			kept = append(kept, op)
		}
	}
	return kept, saved
}
