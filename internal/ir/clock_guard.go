package ir

// ClockGuard is a sufficient condition for deferring a device checkpoint.
// Tags are shared over all widths. Intersecting their conditions may reject
// a safe execution but must never turn a possible device into ordinary RAM.
type ClockGuard struct {
	Inputs uint8
	Limit  uint16 // inclusive, sum of the selected entry registers (except DB)
}

const (
	ClockA uint8 = 1 << iota
	ClockX
	ClockY
	ClockD
	ClockDB
)

// Require uses unsigned sums. Checking X+Y against the smaller limit, for
// example, proves both X and Y separately without a list of per-access tests.
func (g *ClockGuard) Require(inputs uint8, limit uint16) {
	if inputs == 0 {
		return
	}
	if g.Inputs == 0 || limit < g.Limit {
		g.Limit = limit
	}
	g.Inputs |= inputs
}

// ClockSafety summarizes the local IR before any handler sharing or packing.
// Changed invalidates an entry test from a later row joined by fallthrough.
type ClockSafety struct {
	Guard   ClockGuard
	Exact   bool
	Changed uint8
}

func (s *ClockSafety) Append(next ClockSafety) {
	s.Exact = s.Exact || next.Exact || next.Guard.Inputs&s.Changed != 0
	s.Guard.Require(next.Guard.Inputs, next.Guard.Limit)
	s.Changed |= next.Changed
}

type clockBound struct {
	input uint8 // original register that still bounds the live value, or zero
	upper uint16
}

type ClockProof struct {
	ClockSafety
	a, x, y clockBound
}

func NewClockProof() ClockProof {
	return ClockProof{a: clockBound{ClockA, 65535}, x: clockBound{ClockX, 65535}, y: clockBound{ClockY, 65535}}
}

func (p *ClockProof) register(r Reg) clockBound {
	switch r {
	case A:
		return p.a
	case X:
		return p.x
	case Y:
		return p.y
	}
	return clockBound{upper: 65535}
}

func (p *ClockProof) assign(r Reg, v clockBound, m, x uint8) {
	if x == 1 && (r == X || r == Y) {
		v.upper = min(v.upper, 255)
	}
	switch r {
	case A:
		// An 8-bit write preserves B. The high byte is not bounded by
		// the immediate, even if a later transfer widens the index.
		if m == 1 {
			v = clockBound{upper: 65535}
		}
		p.a = v
		p.Changed |= ClockA
	case X:
		p.x = v
		p.Changed |= ClockX
	case Y:
		p.y = v
		p.Changed |= ClockY
	case D:
		p.Changed |= ClockD
	case DB:
		p.Changed |= ClockDB
	}
}

// Observe consumes one freshly lowered guest instruction at its entry
// widths. possible is the conservative decoder verdict. Only explicit IR
// memory operands can discharge a device barrier. CLI, waits, indirect
// transfers and opaque instructions retain their original verdict.
func (p *ClockProof) Observe(ops []Op, m, x uint8, possible bool) {
	if p.Exact {
		return
	}
	covered := false
	unknown := clockBound{upper: 65535}
	var known Value
	value := unknown
	for _, raw := range ops {
		switch op := raw.(type) {
		case Read:
			if possible && !p.access(op.Seg, op.Width, false) {
				p.Exact = true
			}
			covered = true
		case Write:
			if possible && !p.access(op.Seg, op.Width, true) {
				p.Exact = true
			}
			covered = true
		case IncMem:
			// Includes a read and a write. Never apply the write-only
			// multiply exemption to a read-modify-write instruction.
			if possible && (!p.access(op.Seg, op.Width, false) || !p.access(op.Seg, op.Width, true)) {
				p.Exact = true
			}
			covered = true
		case ConstI:
			value, known = clockBound{upper: uint16(op.Value)}, op.Out
		case Alu:
			if op.Kind == And && op.Out != nil && op.RHS == known {
				known = *op.Out // a mask bounds the result for every possible LHS
			} else {
				value = unknown
			}
		case WriteReg:
			v := unknown
			if op.Src == known {
				v = value
			}
			p.assign(op.Reg, v, m, x)
		case Transfer:
			p.assign(op.Destination, p.register(op.Source), m, x)
		case PullReg:
			p.assign(op.Reg, unknown, m, x)
		case IncReg:
			v := unknown
			if op.Delta == 1 {
				// Wrap to zero only decreases the upper bound.
				v.upper = uint16(min(65535, int(p.register(op.Reg).upper)+1))
			}
			p.assign(op.Reg, v, m, x)
		case ExchangeAccumulatorBytes:
			p.assign(A, unknown, m, x)
		case SepFlags:
			if op.Mask&0x10 != 0 {
				p.assign(X, p.x, m, 1)
				p.assign(Y, p.y, m, 1)
			}
		case ReadReg, SetNZ, SetFlag, RepFlags, Shift, BitTest, Push, PushReg, Nop:
		default:
			// A future lowering must not silently preserve register facts.
			p.a, p.x, p.y = unknown, unknown, unknown
			p.Changed |= ClockA | ClockX | ClockY | ClockD | ClockDB
			if possible {
				p.Exact = true
			}
		}
	}
	p.Exact = p.Exact || possible && !covered
}

func (p *ClockProof) access(seg SegRef, width int, write bool) bool {
	if seg.AddressParameter != nil || seg.Offset > 65535 || (width != 1 && width != 2) {
		return false
	}
	end := seg.Offset + uint32(width) - 1
	if end > 65535 {
		return false
	}
	switch seg.Kind {
	case Direct:
		if seg.Offset > 255 || p.Changed&ClockD != 0 {
			return false
		}
	case AbsoluteBank, Long:
		if seg.Kind == Long && (seg.Bank == nil || *seg.Bank&0x7f >= 0x40) {
			return false
		}
		if seg.Index == nil {
			// These writes and reads are synchronous in the stock CPU.
			// A dynamic DB must still map the system registers.
			math := write && seg.Offset >= 0x4202 && end <= 0x4206 ||
				!write && seg.Offset >= 0x4214 && end <= 0x4217
			if !math {
				return false
			}
			if seg.Kind == AbsoluteBank {
				if p.Changed&ClockDB != 0 {
					return false
				}
				p.Guard.Require(ClockDB, 65535)
			}
			return true
		}
	default:
		return false
	}
	if seg.Index == nil || (*seg.Index != X && *seg.Index != Y) {
		return false
	}
	limit := uint32(0x1fff)
	if seg.Offset >= 0x8000 {
		limit = 0xffff
	} // stop before a bank crossing
	if end > limit {
		return false
	}
	limit -= end
	// Only a proven write (assign) truncates an index. The width flag
	// alone cannot bound a live-in left by a block move.
	idx := p.register(*seg.Index)
	// D and S below $1f00 and no board-specific mappings outside the
	// normal I/O window are already required by --clock-coarse.
	var base uint32
	if seg.Kind == Direct {
		base = 0x1eff
	}
	if base+uint32(idx.upper) <= limit {
		return true
	}
	if base != 0 && uint32(idx.upper) <= limit {
		p.Guard.Require(ClockD, uint16(limit-uint32(idx.upper)))
		return true
	}
	if idx.input == 0 {
		return false
	}
	inputs := idx.input
	if base != 0 {
		inputs |= ClockD
	}
	p.Guard.Require(inputs, uint16(limit))
	return true
}
