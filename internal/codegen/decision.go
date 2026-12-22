package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// DecisionInstruction lowers one instruction admitted by RoutineFlow.DecisionGraphs.
// Every register update stays in an unobservable scalar copy. An address that
// could wrap, straddle WRAM, hit a mapper or invoke a callback must restart at
// the original root, even when earlier nodes have already changed the index.
func DecisionInstruction(ops []ir.Op, m, x uint8, reject string) ([]string, error) {
	return decisionInstruction(ops, m, x, reject, false, false)
}

// WRAMGuards checks the widest access for each entry-relative expression.
// Use unsigned arithmetic for address addition and guest width only for
// the induction variable. No address truncation can hide a bank crossing.
func WRAMGuards(b ir.WRAMBlock, x uint8) string {
	return wramGuards(b, x, false)
}

func wramGuards(b ir.WRAMBlock, x uint8, live bool) string {
	var tests []string
	if b.FullBank {
		tests = append(tests, "((real->DB & 0xfeu) != 0x7eu)")
	} else if b.CheckDB {
		tests = append(tests, "(real->DB & 0x40u)")
	}
	for _, g := range b.Guards {
		var terms []string
		if g.Direct {
			terms = append(terms, "(uint32)real->D")
		}
		if g.Index != "" {
			term := regName(g.Index)
			if g.Delta != 0 {
				if live {
					term = fmt.Sprintf("((%s + (%d)) & (cpu->x_flag ? 0xffu : 0xffffu))", term, g.Delta)
				} else {
					term = fmt.Sprintf("(%s)(%s + (%d))", ctype(ir.IndexWidth(x)), term, g.Delta)
				}
			}
			terms = append(terms, term)
		}
		tests = append(tests, fmt.Sprintf("(%s > 0x%xu)", strings.Join(terms, " + "), g.Limit))
	}
	return strings.Join(tests, " || ")
}

// WRAMInstruction is for blocks preflighted by WRAMGuards. Preserve byte
// order and aliasing by using the shipping WRAM accessors in guest order.
func WRAMInstruction(ops []ir.Op, m, x uint8) ([]string, error) {
	return decisionInstruction(ops, m, x, "", true, false)
}

func wramAddress(seg ir.SegRef) string {
	addr := wramOffset(seg)
	if seg.Kind == ir.Direct {
		addr += " + real->D"
	}
	return addr
}

func decisionInstruction(ops []ir.Op, m, x uint8, reject string, checked, fullBank bool) ([]string, error) {
	address := func(seg ir.SegRef) string {
		v := wramAddress(seg)
		if fullBank && seg.Kind == ir.AbsoluteBank {
			return "(((uint32)real->DB & 1u) << 16) + " + v
		}
		return v
	}
	var lines []string
	for _, raw := range ops {
		switch op := raw.(type) {
		case ir.Write:
			if !checked {
				return nil, fmt.Errorf("unchecked decision write")
			}
			lines = append(lines, fmt.Sprintf("sr_write_wram%d(real, %s, (%s)%s);", 8*op.Width, address(op.Seg), ctype(op.Width), valueName(op.Src)))
		case ir.IncMem:
			if !checked {
				return nil, fmt.Errorf("unchecked decision increment")
			}
			lines = append(lines, fmt.Sprintf("{ uint32 addr = %s;", address(op.Seg)),
				fmt.Sprintf("  %s v = (%s)(sr_read_wram%d(real, addr) + (%d));", ctype(op.Width), ctype(op.Width), 8*op.Width, op.Delta),
				fmt.Sprintf("  sr_write_wram%d(real, addr, v);", 8*op.Width))
			lines = appendIndented(lines, setNZNoP("v", op.Width), "  ")
			lines = append(lines, "}")
		case ir.Read:
			if checked {
				lines = append(lines, fmt.Sprintf("%s %s = sr_read_wram%d(real, %s);", ctype(op.Width), valueName(op.Out), op.Width*8, address(op.Seg)))
				continue
			}
			addr := fmt.Sprintf("0x%xu", op.Seg.Offset)
			if op.Seg.Index != nil {
				addr += " + " + regName(*op.Seg.Index)
			}
			size := 0x2000
			switch op.Seg.Kind {
			case ir.Direct:
				addr += " + real->D"
			case ir.AbsoluteBank:
				lines = append(lines, "if (real->DB & 0x40u) goto "+reject+";")
			case ir.WorkRAM:
				size = 0x20000
			default:
				return nil, fmt.Errorf("unknown decision address")
			}
			name := valueName(op.Out)
			lines = append(lines, fmt.Sprintf("unsigned addr%s = %s;", name, addr),
				fmt.Sprintf("if (addr%s > 0x%xu) goto %s;", name, size-op.Width, reject),
				fmt.Sprintf("%s %s = sr_read_wram%d(real, addr%s);", ctype(op.Width), name, 8*op.Width, name))
		case ir.ReadReg:
			lines = append(lines, fmt.Sprintf("uint16 %s = %s;", valueName(op.Out), regName(op.Reg)))
		case ir.WriteReg:
			w, ok := ir.WriteFacts(op.Reg, op.Width, m, x)
			if !ok || !ir.IsGeneralRegister(op.Reg) {
				return nil, fmt.Errorf("unsupported decision register write")
			}
			val := valueName(op.Src)
			if w.KeepsHigh {
				val = preserveHigh("cpu->A", val)
			} else if w.Width == 1 {
				val = zeroExtendLow(val)
			}
			lines = append(lines, fmt.Sprintf("%s = (uint16)(%s);", regName(op.Reg), val))
		case ir.ShiftRun:
			if _, ok := ir.LocalRegisterEffect(op); !ok || len(ops) != 1 {
				return nil, fmt.Errorf("invalid scalar shift run")
			}
			lines = append(lines, emitShiftRunValue(op)...)
			lines = append(lines, scalarWrite(ir.A, op.WriteWidth, "_shift_value"))
		case ir.ConstI, ir.ReadParameter, ir.Alu, ir.Shift, ir.SetFlag, ir.SetNZ, ir.Transfer, ir.IncReg, ir.BitTest:
			if _, bound := raw.(ir.ReadParameter); bound && !checked {
				return nil, fmt.Errorf("unchecked decision operand")
			}
			body, err := EmitOperation(nil, raw)
			if err != nil {
				return nil, err
			}
			lines = append(lines, body...)
		default:
			return nil, fmt.Errorf("unsupported decision instruction %T", raw)
		}
	}
	return lines, nil
}
