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
	f, ok := ImmediateFacts(s)
	k := f.ALU.Kind
	return logicStep{f.Literal, f.Reg, f.ALU, f.Destination}, ok && !f.NZ && f.Reg.Reg == A && (k == And || k == Or || k == Xor)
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
		k.Value = logicValue(rhs.op.Kind, lhs.k.Value, k.Value)
		return []Op{k, rhs.read, rhs.op, rhs.write}, "LOGIC_CHAIN"
	}
	load, ok := LoadFacts(first)
	wr := load.Destination
	if !ok || wr.Reg != A || wr.Width != rhs.write.Width {
		return nil, ""
	}
	if load.Immediate {
		if load.Literal.Width != rhs.op.Width {
			return nil, ""
		}
	} else if a := load.Read; a.SitePC != 0 || a.SiteParameter != nil || a.Seg.AddressParameter != nil || a.Width != rhs.op.Width {
		return nil, ""
	}
	v := wr.Src
	if v == rhs.k.Out || v == *rhs.op.Out {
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
	if load.NZ {
		out = append(out, first[2])
	}
	op := rhs.op
	op.LHS = v
	return append(out, rhs.k, op, rhs.write), "LOAD_LOGIC"
}
