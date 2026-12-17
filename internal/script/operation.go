package script

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
)

func validInstruction(i *cpu65816.Instruction, m, x uint8) bool {
	if i == nil || m > 1 || x > 1 || i.M != m || i.X != x || i.DispatchOpen || i.NativeReturnTable != nil ||
		i.DispatchKind != "" || len(i.DispatchEntries) != 0 || i.DispatchTerminal || i.DispatchReturn != nil {
		return false
	}
	// Lower assumes a well-formed instruction. Do not interpret malformed
	// addressing modes, unrecognized mnemonics or a truncated operand.
	data := [4]byte{i.Opcode, byte(i.Operand), byte(i.Operand >> 8), byte(i.Operand >> 16)}
	d, err := cpu65816.Decode(data[:], 0, uint16(i.Address), byte(i.Address>>16), m, x)
	if err != nil || d == nil || d.Mode != i.Mode || d.Mnemonic != i.Mnemonic || d.Operand != i.Operand ||
		(i.Length != 0 && d.Length != i.Length) {
		return false
	}
	return true
}

// Operation emits a single scoped instruction. The caller proves native
// binary mode, 16-bit A/X/Y, D=0, a low WRAM mirror in DB, and no observed
// accesses. It owns control flow, device boundaries and the real stack.
// a/x/y and n/z/v/c are the live register mirrors. p is the separately
// cached P byte, which is intentionally not updated by every flag writer.
func Operation(i *cpu65816.Instruction) (string, bool) {
	return operation(i, nil)
}

// A speculative path can supply its own guarded word reads and deferred
// writes. The scalar operation and flag lowering stay identical.
type wordAccess func(seg ir.SegRef, value string, write bool) (string, bool)

func operation(i *cpu65816.Instruction, memory wordAccess) (string, bool) {
	return emitOperation(i, memory, true)
}
func emitOperation(i *cpu65816.Instruction, memory wordAccess, cacheNZ bool) (string, bool) {
	if !validInstruction(i, 0, 0) {
		return "", false
	}
	next := 0
	ops := lowering.Lower(i, func() ir.Value { next++; return ir.Value{ID: next} })
	var b strings.Builder
	b.WriteString("{ ")
	emit := func(format string, args ...any) { fmt.Fprintf(&b, format+" ", args...) }
	nz := func(value string, cache bool) {
		emit("z = (%s == 0); n = %s >> 15;", value, value)
		if cache && cacheNZ {
			emit("p = (uint8)((p & ~0x82u) | (n << 7) | (z << 1));")
		}
	}
	reg := func(r ir.Reg) string {
		switch r {
		case ir.A:
			return "a"
		case ir.X:
			return "x"
		case ir.Y:
			return "y"
		}
		return ""
	}
	val := func(v ir.Value) string { return fmt.Sprintf("sc_v%d", v.ID) }
	var prepared string
	for _, raw := range ops {
		switch op := raw.(type) {
		case ir.ConstI:
			emit("uint16 %s = 0x%04xu;", val(op.Out), op.Value)
		case ir.ReadReg:
			if reg(op.Reg) == "" {
				return "", false
			}
			emit("uint16 %s = %s;", val(op.Out), reg(op.Reg))
		case ir.WriteReg:
			if reg(op.Reg) == "" {
				return "", false
			}
			emit("%s = %s;", reg(op.Reg), val(op.Src))
		case ir.SetNZ:
			nz(val(op.Src), true)
		case ir.SetFlag:
			switch op.Flag {
			case ir.C:
				emit("c = %d; p = (uint8)((p & ~1u) | c);", op.Value)
			case ir.V:
				emit("v = %d; p = (uint8)((p & ~0x40u) | (v << 6));", op.Value)
			default:
				return "", false
			}
		case ir.Transfer:
			src, dst := reg(op.Source), reg(op.Destination)
			if src == "" || dst == "" {
				return "", false
			}
			emit("%s = %s;", dst, src)
			nz(dst, true)
		case ir.ExchangeAccumulatorBytes:
			emit("a = (uint16)((a << 8) | (a >> 8)); z = ((uint8)a == 0); n = (a >> 7) & 1u;")
		case ir.BitTest:
			u := val(op.Operand)
			emit("z = ((a & %s) == 0);", u)
			if !op.ZOnly {
				emit("n = %s >> 15; v = (%s >> 14) & 1u;", u, u)
			}
		case ir.Alu:
			l, r := val(op.LHS), val(op.RHS)
			if op.Kind == ir.Compare {
				emit("c = (%s >= %s); uint16 sc_diff = (uint16)(%s - %s);", l, r, l, r)
				nz("sc_diff", false)
				continue
			}
			if op.Out == nil {
				return "", false
			}
			dst := val(*op.Out)
			switch op.Kind {
			case ir.Add:
				emit("uint32 sc_sum = (uint32)%s + %s + c; uint16 %s = (uint16)sc_sum;", l, r, dst)
				emit("c = sc_sum >> 16; v = ((%s ^ %s) & (%s ^ %s)) >> 15;", l, dst, r, dst)
			case ir.Sub:
				emit("uint32 sc_diff = (uint32)%s - %s - (1u - c); uint16 %s = (uint16)sc_diff;", l, r, dst)
				emit("c = (sc_diff <= 0xffffu); v = ((%s ^ %s) & (%s ^ %s)) >> 15;", l, r, l, dst)
			case ir.And, ir.Or, ir.Xor:
				symbol := map[ir.AluKind]string{ir.And: "&", ir.Or: "|", ir.Xor: "^"}[op.Kind]
				emit("uint16 %s = (uint16)(%s %s %s);", dst, l, symbol, r)
			default:
				return "", false
			}
			nz(dst, false)
		case ir.Shift:
			s, d := val(op.Src), val(op.Out)
			switch op.Kind {
			case ir.ASL, ir.ROL:
				carry := ""
				if op.Kind == ir.ROL {
					carry = " | c"
				}
				emit("uint16 %s = (uint16)((%s << 1)%s); c = %s >> 15;", d, s, carry, s)
			case ir.LSR, ir.ROR:
				carry := ""
				if op.Kind == ir.ROR {
					carry = " | (c << 15)"
				}
				emit("uint16 %s = (uint16)((%s >> 1)%s); c = %s & 1u;", d, s, carry, s)
			default:
				return "", false
			}
			nz(d, false)
		case ir.IncReg:
			r := reg(op.Reg)
			if r == "" {
				return "", false
			}
			emit("%s = (uint16)(%s + (%d));", r, r, op.Delta)
			nz(r, false)
		case ir.Read:
			if memory != nil {
				s, ok := memory(op.Seg, val(op.Out), false)
				if !ok {
					return "", false
				}
				emit("%s", s)
				continue
			}
			access, ok := scriptAddress(op.Seg)
			if !ok {
				return "", false
			}
			prepared = access.prepare
			emit("%suint16 %s = %s;", prepared, val(op.Out), access.read())
		case ir.Write:
			if memory != nil {
				s, ok := memory(op.Seg, val(op.Src), true)
				if !ok {
					return "", false
				}
				emit("%s", s)
				continue
			}
			access, ok := scriptAddress(op.Seg)
			if !ok {
				return "", false
			}
			// Memory shifts lower to Read + Shift + Write. Reuse their
			// already computed 24-bit indexed address.
			if prepared != "" {
				if access.prepare != prepared {
					return "", false
				}
				access.prepare = ""
			}
			emit("%s%s", access.prepare, access.write(val(op.Src)))
		case ir.IncMem:
			if memory != nil {
				return "", false
			}
			access, ok := scriptAddress(op.Seg)
			if !ok {
				return "", false
			}
			emit("%suint16 sc_mem = (uint16)(%s + (%d)); %s", access.prepare, access.read(), op.Delta, access.write("sc_mem"))
			nz("sc_mem", false)
		case ir.BitSetMem, ir.BitClearMem:
			if memory != nil {
				return "", false
			}
			var seg ir.SegRef
			symbol := "|"
			if set, ok := raw.(ir.BitSetMem); ok {
				seg = set.Seg
			} else {
				seg = raw.(ir.BitClearMem).Seg
				symbol = "& ~"
			}
			access, ok := scriptAddress(seg)
			if !ok {
				return "", false
			}
			emit("%suint16 sc_mem = %s; z = ((sc_mem & a) == 0); %s", access.prepare, access.read(), access.write("(uint16)(sc_mem "+symbol+" a)"))
		case ir.Nop:
			if i.Mnemonic != "NOP" {
				return "", false
			}
		default:
			return "", false
		}
	}
	b.WriteString("}")
	return b.String(), true
}

type scriptAccess struct{ prepare, load, store, args string }

func (m scriptAccess) read() string { return m.load + "(cpu, " + m.args + ")" }
func (m scriptAccess) write(value string) string {
	return m.store + "(cpu, " + m.args + ", " + value + ");"
}

// Direct-page indexing wraps at 16 bits in bank zero. Absolute, indirect-Y
// and long indexing carry into the bank. Read a pointer only once and use
// the same effective address for both halves of a read-modify-write.
func scriptAddress(s ir.SegRef) (scriptAccess, bool) {
	offset := fmt.Sprintf("0x%04xu", s.Offset)
	index := ""
	if s.Index != nil {
		switch *s.Index {
		case ir.X:
			index = " + x"
		case ir.Y:
			index = " + y"
		default:
			return scriptAccess{}, false
		}
	}
	if index == "" && s.Offset <= 0x1ffe && (s.Kind == ir.Direct || s.Kind == ir.AbsoluteBank) {
		return scriptAccess{"", "sr_sc_word", "sr_sc_store", offset}, true
	}
	bank := "cpu->DB"
	switch s.Kind {
	case ir.Direct:
		return scriptAccess{"", "sr_sc_read", "sr_sc_write", "(uint16)(" + offset + index + ")"}, true
	case ir.AbsoluteBank:
	case ir.Long:
		if s.Bank == nil {
			return scriptAccess{}, false
		}
		bank = fmt.Sprintf("0x%02xu", *s.Bank)
	case ir.DPIndirect:
		offset = "sr_sc_word(cpu, " + offset + ")"
	case ir.DPIndirectX:
		offset = "cpu_read16_dp(cpu, (uint16)(x + " + offset + "))"
	case ir.DPIndirectLong:
		bank = "cpu->ram[" + offset + " + 2u]"
		offset = "sr_sc_word(cpu, " + offset + ")"
	default:
		return scriptAccess{}, false
	}
	access := scriptAccess{load: "cpu_read16", store: "cpu_write16", args: bank + ", " + offset}
	if index != "" {
		access.prepare = "uint32 sc_addr = ((uint32)" + bank + " << 16) + " + offset + index + "; "
		access.args = "(uint8)(sc_addr >> 16), (uint16)sc_addr"
	}
	return access, true
}
