package ir

// An immediate logic operation has no implicit carry, decimal or bus input.
// Verify each SSA link instead of recognizing a mnemonic or an emitted string.
type logicStep struct {
	k     ConstI
	read  ReadReg
	op    Alu
	write WriteReg
}

func immediateLogic(s []Op) (logicStep, bool) {
	if len(s) != 4 {
		return logicStep{}, false
	}
	k, a := s[0].(ConstI)
	read, b := s[1].(ReadReg)
	op, c := s[2].(Alu)
	wr, d := s[3].(WriteReg)
	return logicStep{k, read, op, wr}, a && b && c && d && op.Out != nil &&
		(op.Kind == And || op.Kind == Or || op.Kind == Xor) && k.Width == op.Width &&
		(op.Width == 1 || op.Width == 2) && read.Reg == A && wr.Reg == A && wr.Width >= 0 && wr.Width <= 2 &&
		op.LHS == read.Out && op.RHS == k.Out && wr.Src == *op.Out && k.Out != read.Out && *op.Out != read.Out && *op.Out != k.Out
}

// FuseSemantic applies to consecutive instructions inside one basic block,
// after status tuning. Keep distinct definitions of packed P and live N/Z.
func FuseSemantic(first, second []Op) ([]Op, string) {
	rhs, ok := immediateLogic(second)
	if !ok {
		return nil, ""
	}
	if lhs, match := immediateLogic(first); match && lhs.op.Width == rhs.op.Width && lhs.op.Kind == rhs.op.Kind &&
		lhs.write.Width == rhs.write.Width && (lhs.op.Width == 1 || lhs.write.Width == 2) {
		// Combine masks, retaining only the final logical N/Z. Neither ALU
		// updates packed P. A live 16-bit write can preserve the high byte
		// in narrow mode, so require an explicit full write for that case.
		k := rhs.k
		switch rhs.op.Kind {
		case And:
			k.Value &= lhs.k.Value
		case Or:
			k.Value |= lhs.k.Value
		case Xor:
			k.Value ^= lhs.k.Value
		}
		return []Op{k, rhs.read, rhs.op, rhs.write}, "LOGIC_CHAIN"
	}
	if len(first) != 2 && len(first) != 3 {
		return nil, ""
	}
	wr, ok := first[1].(WriteReg)
	if !ok || wr.Reg != A || wr.Width != rhs.write.Width {
		return nil, ""
	}
	var v Value
	switch a := first[0].(type) {
	case Read:
		if a.SitePC != 0 || a.SiteParameter != nil || a.Seg.AddressParameter != nil || a.Width != rhs.op.Width {
			return nil, ""
		}
		v = a.Out
	case ConstI:
		if a.Width != rhs.op.Width {
			return nil, ""
		}
		v = a.Out
	default:
		return nil, ""
	}
	if v != wr.Src || v == rhs.k.Out || v == *rhs.op.Out {
		return nil, ""
	}
	if rhs.op.Width == 2 && wr.Width != 2 {
		// The prior load may preserve the accumulator high byte. Only forward
		// across a dynamic write when the mask erases all eight high bits.
		high := rhs.k.Value & 0xff00
		if !(rhs.op.Kind == And && high == 0 || rhs.op.Kind == Or && high == 0xff00) {
			return nil, ""
		}
	}
	out := []Op{first[0]}
	if len(first) == 3 {
		nz, ok := first[2].(SetNZ)
		if !ok || nz.Src != v || nz.Width != rhs.op.Width {
			return nil, ""
		}
		out = append(out, nz)
	}
	op := rhs.op
	op.LHS = v
	return append(out, rhs.k, op, rhs.write), "LOAD_LOGIC"
}
