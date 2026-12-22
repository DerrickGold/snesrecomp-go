package ir

// PollFact describes the value responsible for the tested flags. A caller
// must still prove the CFG retry edge, device contract and observer guards.
type PollFact struct {
	Read     Read
	Register Reg
	Compare  bool
	Branch   CondBranch
}

func PollFacts(producer, branch []Op) (PollFact, bool) {
	br, ok := BranchFacts(branch)
	if !ok {
		return PollFact{}, false
	}
	p := PollFact{Branch: br}
	if load, ok := LoadFacts(producer); ok && !load.Immediate && load.NZ {
		if br.Flag != ZF && br.Flag != N {
			return PollFact{}, false
		}
		p.Read, p.Register = load.Read, load.Destination.Reg
	} else if c, ok := CompareFacts(producer); ok && !c.Immediate && !c.RegisterFirst && br.Flag == ZF && c.ALU.Omit == 0 {
		p.Read, p.Register, p.Compare = c.Read, c.Reg.Reg, true
	} else {
		return PollFact{}, false
	}
	r := p.Read
	return p, IsGeneralRegister(p.Register) && r.SitePC == 0 && r.SiteParameter == nil && r.Seg.Index == nil && r.Seg.AddressParameter == nil
}

func (p PollFact) APU() bool {
	s := p.Read.Seg
	return p.Branch.Flag == ZF && p.Read.Width >= 1 && p.Read.Width <= 2 && s.Offset >= 0x2140 && s.Offset <= 0x2144-uint32(p.Read.Width) &&
		(s.Kind == AbsoluteBank && s.Bank == nil || s.Kind == Long && s.Bank != nil && SystemBank(*s.Bank))
}

func AccumulatorPoll(compare, branch []Op) (Read, bool) {
	p, ok := PollFacts(compare, branch)
	if !ok || !p.APU() || p.Read.Seg.Kind != Long || !p.Compare || p.Register != A {
		return Read{}, false
	}
	return p.Read, true
}
