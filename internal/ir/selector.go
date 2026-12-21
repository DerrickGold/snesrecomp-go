package ir

import "github.com/DerrickGold/snesrecomp-go/internal/ir/value"

// SelectorBounds interprets the suffix of a single decoded block, with
// unknown entry registers. This is a report-only overapproximation. An
// unknown call, width change or unsupported operation forgets the prefix.
func SelectorBounds(body [][]Op, m, x uint8) value.Bounds {
	aw, xw := 2-int(m), 2-int(x)
	a, index := value.Below(aw), value.Below(xw)
	reset := func() { a, index = value.Below(aw), value.Below(xw) }
	for _, ins := range body {
		if len(ins) == 0 {
			reset()
			continue
		}
		if s, ok := immediateLogic(ins); ok && s.op.Width == aw && s.op.Kind == And {
			a = a.And(s.k.Value & value.Mask(aw))
			continue
		}
		if len(ins) == 1 {
			switch op := ins[0].(type) {
			case Transfer:
				if op.Destination == X && op.Source == A {
					// TAX reads B:A when X is wide, even with an eight-bit A.
					if x == 1 {
						index = a.Low()
					} else if m == 0 {
						index = a
					} else {
						// B is unknown, but it cannot change any of the low bits.
						index = value.Bounds{Min: a.Min, Max: 0xff00 + a.Max, Bits: a.Bits, Rem: a.Rem}
					}
					continue
				}
				if op.Destination == A && op.Source == X {
					a = index
					if m == 1 {
						a = a.Low()
					}
					continue
				}
			case IncReg:
				if delta, ok := IndexDelta(op, X); ok {
					index = index.Add(delta, xw)
					continue
				}
			case Nop, SetFlag:
				continue
			}
		}
		if len(ins) == 2 || len(ins) == 3 {
			if dst, ok := ins[1].(WriteReg); ok {
				v := value.Below(2)
				switch src := ins[0].(type) {
				case ConstI:
					v = value.Exactly(src.Value & value.Mask(src.Width))
				case Read:
					v = value.Below(src.Width)
				default:
					reset()
					continue
				}
				switch dst.Reg {
				case X:
					index = v
					if x == 1 {
						index = index.Low()
					}
				case A:
					a = v
					if m == 1 {
						a = a.Low()
					}
				case Y:
				default:
					reset()
				}
				continue
			}
		}
		if len(ins) == 3 {
			read, r := ins[0].(ReadReg)
			shift, s := ins[1].(Shift)
			dst, d := ins[2].(WriteReg)
			if r && s && d && read.Reg == A && dst.Reg == A && shift.Width == aw && shift.Src == read.Out && dst.Src == shift.Out {
				switch shift.Kind {
				case ASL:
					a = a.Shl(aw)
					continue
				case LSR:
					a = a.Shr()
					continue
				}
			}
		}
		reset()
	}
	return index
}
