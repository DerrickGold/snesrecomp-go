package ir

// BeamWait describes a candidate following the $2137 counter latch. Read
// names the counter register in the enclosing Wait. Exactly one comparison
// is present. A port must still check the live bank, latch enable and
// low/high read phase, resolve the comparison address and respect events.
// No beam motion or bus reads are inferred from the report alone.
type BeamWait struct {
	HeaderPC  uint32     `json:"header_pc"`
	Mask      uint16     `json:"mask"`
	Equal     *uint8     `json:"equal,omitempty"`
	EqualRead *SegRef    `json:"equal_read,omitempty"`
	Range     *BeamRange `json:"range,omitempty"`
}

type BeamRange struct {
	Min   uint8 `json:"min"`
	Limit uint8 `json:"limit_exclusive"`
}

// Called at the first BNE back to the latch, including a split SEP #$20.
func beamCounterWait(f RoutineFlow, at int, body [][]Op) (Wait, bool) {
	b := f.Blocks[at]
	if b.M != 1 || len(body) < 3 || len(body) > 7 {
		return Wait{}, false
	}
	if len(body[0]) == 1 && body[0][0] == (SepFlags{Mask: 0x20}) {
		body = body[1:]
	}
	latch, _, ok := byteLoad(body[0])
	if !ok || latch.Seg != (SegRef{Kind: AbsoluteBank, Offset: 0x2137}) {
		return Wait{}, false
	}
	header := b.Exit.Edges[1].Target
	beam := BeamWait{HeaderPC: f.Blocks[header].PC}
	// LDA counter / XBA / LDA counter / XBA leaves the low byte in A.
	// CMP #line (or CMP memory) / BNE checks only those eight bits.
	if len(body) == 6 && isXBA(body[2]) && isXBA(body[4]) {
		low, _, a := byteLoad(body[1])
		high, _, d := byteLoad(body[3])
		if a && d && isCounter(low.Seg) && high.Seg == low.Seg &&
			beamCompare(body[5], A, ZF, &beam) {
			beam.Mask = 0xff
			return Wait{Kind: BeamCounterPoll, Read: &low.Seg, Width: 1, Beam: &beam}, true
		}
	}
	// LDX/Y counter / LDA counter / AND #1 / BNE rejects the ninth
	// counter bit. Require both subsequent unsigned bounds on the low byte.
	if b.X != 1 || (len(body) != 3 && len(body) != 4) {
		return Wait{}, false
	}
	reg := X
	lo, _, ok := byteLoadInto(body[1], reg)
	if !ok {
		reg = Y
		lo, _, ok = byteLoadInto(body[1], reg)
	}
	if !ok || !isCounter(lo.Seg) || !highBitTest(body[2:], lo.Seg) {
		return Wait{}, false
	}
	min, next, ok := beamBound(f, b.Exit.Edges[0].Target, header, reg, 0)
	if !ok {
		return Wait{}, false
	}
	limit, out, ok := beamBound(f, next, header, reg, 1)
	if !ok || min >= limit || out == header || out == at || out == b.Exit.Edges[0].Target || out == next {
		return Wait{}, false
	}
	beam.Mask = 0x1ff
	beam.Range = &BeamRange{Min: min, Limit: limit}
	return Wait{Kind: BeamCounterPoll, Read: &lo.Seg, Width: 1, Beam: &beam}, true
}

func isCounter(s SegRef) bool {
	return s == (SegRef{Kind: AbsoluteBank, Offset: 0x213c}) ||
		s == (SegRef{Kind: AbsoluteBank, Offset: 0x213d})
}

func isXBA(ops []Op) bool {
	return len(ops) == 1 && ops[0] == (ExchangeAccumulatorBytes{})
}

func highBitTest(body [][]Op, counter SegRef) bool {
	if len(body) == 2 {
		r, _, ok := byteLoad(body[0])
		and, match := immediateLogic(body[1])
		return ok && r.Seg == counter && match && and.op.Kind == And && and.k.Value == 1 &&
			and.op.Width == 1 && and.write.Width != 2 && !and.op.Omit.Has(ZF)
	}
	if len(body[0]) == 0 {
		return false
	}
	r, ok := body[0][0].(Read)
	mask, match := fusedByteAnd(body[0], r)
	return ok && r.Width == 1 && r.Seg == counter && r.SitePC == 0 && r.SiteParameter == nil &&
		match && mask == 1
}

func beamCompare(ops []Op, reg, flag Reg, target *BeamWait) bool {
	if len(ops) != 3 {
		return false
	}
	r, a := ops[1].(ReadReg)
	cmp, b := ops[2].(Alu)
	if !a || !b || r.Reg != reg || cmp.Kind != Compare || cmp.Width != 1 ||
		cmp.Out != nil || cmp.Omit.Has(flag) || r.Out != cmp.LHS || cmp.LHS == cmp.RHS {
		return false
	}
	switch rhs := ops[0].(type) {
	case ConstI:
		if rhs.Width == 1 && rhs.Out == cmp.RHS && rhs.Value <= 255 {
			v := uint8(rhs.Value)
			target.Equal = &v
			return true
		}
	case Read:
		s := rhs.Seg
		if rhs.Width == 1 && rhs.Out == cmp.RHS && rhs.SitePC == 0 && rhs.SiteParameter == nil &&
			s.Index == nil && s.AddressParameter == nil && s.Bank == nil &&
			(s.Kind == AbsoluteBank && s.Offset < 0x2000 || s.Kind == Direct && s.Offset < 0x100 ||
				s.Kind == WorkRAM && s.Offset < 0x20000) {
			target.EqualRead = &s
			return true
		}
	}
	return false
}

func beamBound(f RoutineFlow, index, header int, reg Reg, take int) (uint8, int, bool) {
	if index < 0 || index >= len(f.Blocks) {
		return 0, 0, false
	}
	b := f.Blocks[index]
	var rhs BeamWait
	if b.M != 1 || b.X != 1 || b.Exit.Opaque || b.Exit.Call != nil || b.Exit.Return != nil ||
		len(b.Exit.Edges) != 2 || b.Exit.Edges[0].Kind != FlowNext || b.Exit.Edges[1].Kind != FlowTaken ||
		b.Exit.Edges[1].Target != header || len(b.Instructions) != 2 || len(b.Instructions[1]) != 1 ||
		b.Instructions[1][0] != (CondBranch{Flag: C, TakeIf: take}) ||
		!beamCompare(b.Instructions[0], reg, C, &rhs) || rhs.Equal == nil {
		return 0, 0, false
	}
	return *rhs.Equal, b.Exit.Edges[0].Target, true
}
