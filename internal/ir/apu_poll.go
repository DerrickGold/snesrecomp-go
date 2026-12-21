package ir

// AccumulatorPoll proves a fixed APU port read compared against unchanged A.
// The caller must also prove that the taken edge returns to this very read
// at the same widths, with no hooks or dispatch boundaries in between.
func AccumulatorPoll(compare, branch []Op) (Read, bool) {
	if len(compare) != 3 || len(branch) != 1 {
		return Read{}, false
	}
	read, r := compare[0].(Read)
	reg, a := compare[1].(ReadReg)
	cmp, c := compare[2].(Alu)
	br, b := branch[0].(CondBranch)
	seg := read.Seg
	if !r || !a || !c || !b || read.SitePC != 0 || read.SiteParameter != nil ||
		seg.Kind != Long || seg.Bank == nil || *seg.Bank&0x40 != 0 ||
		seg.Index != nil || seg.AddressParameter != nil ||
		(read.Width != 1 && read.Width != 2) || seg.Offset < 0x2140 || seg.Offset > 0x2144-uint32(read.Width) ||
		reg.Reg != A || read.Out == reg.Out || cmp.LHS != reg.Out || cmp.RHS != read.Out ||
		cmp.Kind != Compare || cmp.Out != nil || cmp.Width != read.Width || cmp.Omit != 0 ||
		br.Flag != ZF || (br.TakeIf != 0 && br.TakeIf != 1) {
		return Read{}, false
	}
	return read, true
}
