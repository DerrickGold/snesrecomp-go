package ir

// CompactState specializes operations using facts established by emitted IR in
// one block. A decoded M/X variant alone is not proof of the live status: an
// equivalent variant or a game hook can enter the same body with another mode.
type CompactState struct {
	m, x     int
	a, d, db knownValue
	values   map[Value]knownValue
}

type knownValue struct {
	value uint16
	known bool
	byte  bool // The value is in [0, 255], even when its exact bits are unknown.
}

func constantValue(value uint16) knownValue {
	return knownValue{value: value, known: true, byte: value <= 0xff}
}

// Specialize updates facts in execution order, including across operations of
// one guest instruction. Any callback-capable operation drops the facts.
func (s *CompactState) Specialize(ops []Op) {
	s.specialize(ops, false)
}

func (s *CompactState) specialize(ops []Op, composed bool) {
	for i, operation := range ops {
		if composed {
			if effect, ok := LocalRegisterEffect(operation); ok {
				if effect.Destination == A {
					s.a = knownValue{}
				}
				if shift, ok := operation.(ShiftRun); ok && shift.WriteWidth == 0 && s.m != 0 {
					shift.WriteWidth = s.m
					ops[i] = shift
				}
				continue
			}
		}
		switch op := operation.(type) {
		case ConstI:
			value := uint16(op.Value)
			if op.Width == 1 {
				value = uint16(uint8(value))
			}
			if op.Width == 1 || op.Width == 2 {
				s.remember(op.Out, constantValue(value))
			}
		case ReadReg:
			switch op.Reg {
			case A:
				s.remember(op.Out, s.a)
			case D:
				s.remember(op.Out, s.d)
			case DB:
				s.remember(op.Out, s.db)
			case X, Y:
				s.remember(op.Out, knownValue{byte: s.x == 1})
			case B, S, PB, P, M, XF, E, N, V, ZF, C, I, DF:
				// The value is unused by this proof.
			default:
				*s = CompactState{}
			}
		case Read:
			if seg, ok := s.workRAM(op); ok {
				op.Seg = seg
				ops[i] = op
			} else if op.Seg.Kind != WorkRAM {
				*s = CompactState{}
			}
			if op.Width == 1 {
				s.remember(op.Out, knownValue{byte: true})
			}
		case Write:
			if seg, ok := s.workRAM(Read{Seg: op.Seg, Width: op.Width}); ok {
				op.Seg = seg
				ops[i] = op
			}
			// Instrumented builds can still call a WRAM write observer.
			*s = CompactState{}
		case WriteReg:
			value := s.values[op.Src]
			switch op.Reg {
			case A:
				if op.Width == 0 {
					op.Width = s.m
				}
				s.a = accumulatorWrite(s.a, value, op.Width)
			case X, Y:
				if op.Width != 0 {
					break
				}
				op.Width = s.x
				if value.byte {
					// A narrow result is already zero extended in either X mode.
					op.Width = 2
				}
			case D:
				s.d = value
			case DB:
				s.db = knownValue{}
				if value.known {
					s.db = constantValue(uint16(uint8(value.value)))
				}
			default:
				*s = CompactState{}
			}
			ops[i] = op
		case RepFlags, SepFlags:
			change, _ := StatusFacts(op)
			s.setWidths(change)
		case Transfer:
			switch op.Destination {
			case D:
				s.d = knownValue{}
				if op.Source == A {
					s.d = s.a
				}
			case A:
				s.a = knownValue{}
				if op.Source == D {
					s.a = s.d
				}
			case X, Y:
				// The transfer obeys live X and preserves all tracked facts.
			default:
				*s = CompactState{}
			}
		case ShiftRun:
			if !validShiftRun(op) {
				*s = CompactState{}
			} else {
				s.a = knownValue{}
			}
		case BlockMove:
			// The loop can run bus hooks, but assigns DB after the final access.
			// In particular, do not assume that X/Y are still eight-bit values.
			*s = CompactState{db: constantValue(uint16(op.DestinationBank))}
		case Alu, Shift, BitTest, SetNZ, Nop:
			// These change only temporaries and ordinary status bits.
		case SetFlag:
			switch op.Flag {
			case C, V, N, ZF, I, DF:
			default:
				*s = CompactState{}
			}
		default:
			*s = CompactState{}
		}
	}
	// Lowered temporary values have no consumers in the next guest instruction.
	clear(s.values)
}

func (s *CompactState) remember(id Value, value knownValue) {
	if !value.known && !value.byte {
		return
	}
	if s.values == nil {
		s.values = make(map[Value]knownValue)
	}
	s.values[id] = value
}

// A status update establishes only the widths in its mask.
func (s *CompactState) setWidths(change StatusFact) {
	m, x := change.Widths(0, 0)
	if change.Mask&0x20 != 0 {
		s.m = AccumulatorWidth(m)
	}
	if change.Mask&0x10 != 0 {
		s.x = IndexWidth(x)
	}
}

// A write of unknown width proves nothing, and a byte keeps the old B.
func accumulatorWrite(previous, value knownValue, width int) knownValue {
	w, ok := WriteFacts(A, width, unknownMode, unknownMode)
	switch {
	case !ok:
		return knownValue{}
	case !w.KeepsHigh:
		return value
	case previous.known && value.known:
		return constantValue(previous.value&0xff00 | value.value&0xff)
	}
	return knownValue{}
}

func (s CompactState) workRAM(op Read) (SegRef, bool) {
	seg := op.Seg
	if op.SitePC != 0 || op.SiteParameter != nil || seg.AddressParameter != nil ||
		seg.Offset > 0xffff || (op.Width != 1 && op.Width != 2) {
		return SegRef{}, false
	}
	base := seg.Offset
	var bank uint16
	switch seg.Kind {
	case Direct:
		if !s.d.known {
			return SegRef{}, false
		}
		base = uint32(uint16(seg.Offset + uint32(s.d.value)))
	case AbsoluteBank:
		if !s.db.known {
			return SegRef{}, false
		}
		bank = s.db.value
	case Long:
		if seg.Bank == nil {
			return SegRef{}, false
		}
		bank = uint16(*seg.Bank)
	default:
		return SegRef{}, false
	}

	window, ok := WorkRAMBank(byte(bank))
	if !ok {
		return SegRef{}, false
	}
	base += window.Base
	last := base + uint32(op.Width) - 1
	if seg.Index != nil {
		if *seg.Index != X && *seg.Index != Y {
			return SegRef{}, false
		}
		if s.x == 1 {
			last += 0xff
		} else {
			last += 0xffff
		}
	}
	if last >= window.Limit {
		return SegRef{}, false
	}
	return SegRef{Kind: WorkRAM, Offset: base, Index: seg.Index}, true
}
