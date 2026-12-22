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

// overwrites decides at both widths, since the live M and X are not known
// here. Nothing between the two writes changes them, so two live-width
// writes keep or replace B alike.
func overwrites(later, earlier WriteReg) bool {
	for mode := range uint8(2) {
		a, valid := WriteFacts(later.Reg, later.Width, mode, mode)
		b, ok := WriteFacts(earlier.Reg, earlier.Width, mode, mode)
		if !valid || !ok || !a.Covers(b) {
			return false
		}
	}
	return true
}

func collapseRegionState(ops []Op, composed bool) ([]Op, RegionSavings) {
	var saved RegionSavings
	// A read yields the whole word. Only forward a potentially truncated
	// write into uses that consume the low byte exclusively.
	full := make(map[Value]bool)
	for _, raw := range ops {
		switch op := raw.(type) {
		case WriteReg:
			// Never forward a truncated value into a base register.
			if !IsGeneralRegister(op.Reg) {
				full[op.Src] = true
			}
		case Alu, Shift, BitTest, SetNZ, Write,
			Nop, ReadParameter, ConstI, ReadReg, Read, IncReg, ShiftRun, SetFlag, Transfer:
		default:
			return ops, RegionSavings{}
		}
		uses, ok := ValueUses(raw)
		if !ok {
			return ops, RegionSavings{}
		}
		for _, u := range uses {
			if u.Width != 1 {
				full[u.Value] = true
			}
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
				if overwrites(op, result[i].(WriteReg)) {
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
