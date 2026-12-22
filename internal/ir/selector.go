package ir

import "github.com/DerrickGold/snesrecomp-go/internal/ir/value"

// SelectorBounds interprets the suffix of a single decoded block, with
// unknown entry registers. This is a report-only overapproximation. An
// unknown call, width change or unsupported operation forgets the prefix.
func SelectorBounds(body [][]Op, m, x uint8) value.Bounds {
	aw, xw := RegisterWidth(A, m, x), RegisterWidth(X, m, x)
	a, index := value.Below(aw), value.Below(xw)
	reset := func() { a, index = value.Below(aw), value.Below(xw) }
	for _, ins := range body {
		if len(ins) == 0 {
			reset()
			continue
		}
		if s, ok := immediateLogic(ins); ok && s.op.Width == aw && s.op.Kind == And {
			a = ArithmeticBounds(And, aw, a, value.Exactly(s.k.Value&value.Mask(aw)), -1, false)
			continue
		}
		if len(ins) == 1 {
			switch op := ins[0].(type) {
			case Transfer:
				if t, ok := TransferFacts(op, m, x); ok && (op.Source == A && op.Destination == X || op.Source == X && op.Destination == A) {
					src := index
					if op.Source == A {
						src = a
						if aw == 1 && t.Width == 2 {
							// B is unknown, but it cannot change any of the low bits.
							src = value.Word(value.Below(1), a)
						}
					}
					if t.Width == 1 {
						src = src.Low()
					}
					if op.Destination == A {
						a = src // tracks the low byte alone when M is set
					} else {
						index = src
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
		if load, ok := LoadFacts(ins); ok {
			dst := load.Destination
			var v value.Bounds
			if load.Immediate {
				v = value.Exactly(load.Literal.Value & value.Mask(load.Literal.Width))
			} else {
				v = value.Below(load.Read.Width)
			}
			if w, ok := WriteFacts(dst.Reg, dst.Width, m, x); ok && w.Width == 1 {
				v = v.Low()
			}
			switch dst.Reg {
			case X:
				index = v
			case A:
				a = v
			case Y:
			default:
				reset()
			}
			continue
		}
		if shift, dst, ok := ShiftFacts(ins); ok && dst.Reg == A && shift.Width == aw {
			if shift.Kind == ASL || shift.Kind == LSR {
				a = ShiftBounds(shift.Kind, aw, 1, a)
				continue
			}
		}
		reset()
	}
	return index
}
