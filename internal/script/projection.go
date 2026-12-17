package script

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
)

// Projection recognizes a DSP-1 $06 transaction bracketed by a saved and
// restored script cursor. The caller supplies the same proofs as Operation,
// including unobserved WRAM. A miss resumes at TXY, before any guest effects.
// Leave cursor advances and the live indirect jump to the caller.
func Projection(body []*cpu65816.Instruction) (string, int) {
	return emitProjection(body, false)
}

// alignedProjection is for the script planner only. sr_script_available
// proves the WRAM base is aligned. One live index check then determines
// the parity of every field without assuming adjacent or even offsets.
func alignedProjection(body []*cpu65816.Instruction) (string, int) {
	return emitProjection(body, true)
}

func emitProjection(body []*cpu65816.Instruction, aligned bool) (string, int) {
	var pos int
	var m uint8
	take := func(name string, mode cpu65816.AddressingMode) bool {
		if pos >= len(body) {
			return false
		}
		i := body[pos]
		if i == nil || i.Mnemonic != name || i.Mode != mode || !validInstruction(i, m, 0) {
			return false
		}
		pos++
		return true
	}
	arg := func() uint32 { return body[pos-1].Operand }
	imm := func(name string, value uint32) bool { return take(name, cpu65816.IMM) && arg() == value }
	if !take("TXY", cpu65816.IMP) || !take("LDX", cpu65816.DP) {
		return "", 0
	}
	index := arg()
	if !imm("SEP", 0x20) {
		return "", 0
	}
	m = 1
	if !imm("LDA", 6) || !take("STA", cpu65816.ABS) {
		return "", 0
	}
	command := pos - 1
	if !imm("REP", 0x20) {
		return "", 0
	}
	m = 0

	// ASL scratch / ROL A shifts a 32-bit fixed-point coordinate. No
	// assumption about adjacency, alignment, or equality of scratch slots.
	type coordinate struct {
		lo, hi, scratch uint32
		shift           int
	}
	var axes [2]coordinate
	for j := range axes {
		d := &axes[j]
		if !take("LDA", cpu65816.DPX) {
			return "", 0
		}
		d.lo = arg()
		if !take("STA", cpu65816.DP) {
			return "", 0
		}
		d.scratch = arg()
		if !take("LDA", cpu65816.DPX) {
			return "", 0
		}
		d.hi = arg()
		for take("ASL", cpu65816.DP) {
			if arg() != d.scratch || !take("ROL", cpu65816.ACC) || d.shift >= 15 {
				return "", 0
			}
			d.shift++
		}
		if d.shift == 0 || !take("STA", cpu65816.ABS) {
			return "", 0
		}
	}

	// The third input is either constant or a shifted, biased field.
	var third, bias, mask uint32
	shift := 0
	constant := take("LDA", cpu65816.IMM)
	if constant {
		third = arg()
	} else {
		if !take("LDA", cpu65816.DPX) {
			return "", 0
		}
		third = arg()
		for take("LSR", cpu65816.ACC) {
			shift++
			if shift > 15 {
				return "", 0
			}
		}
		if !take("CLC", cpu65816.IMP) || !take("ADC", cpu65816.IMM) {
			return "", 0
		}
		bias = arg()
		if !take("EOR", cpu65816.IMM) {
			return "", 0
		}
		mask = arg()
	}
	if !take("STA", cpu65816.ABS) || !projectionPorts(body[command:pos]) {
		return "", 0
	}
	clearWord := take("STZ", cpu65816.DP)
	clearAt := arg()
	if !take("TYX", cpu65816.IMP) {
		return "", 0
	}

	word := func(offset uint32) string {
		if !aligned {
			return "sr_sc_word"
		}
		if offset&1 != 0 {
			return "sr_sc_odd"
		}
		return "sr_sc_even"
	}
	var b strings.Builder
	emit := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	emit("\n#ifdef SNESRECOMP_DSP1_DIRECT_PROJECTION\n{")
	emit("const uint16 sc_index = %s(cpu, 0x%02xu);", word(index), index)
	// The loaded X, not the script cursor, bounds every indexed word.
	if aligned {
		emit("if ((sc_index & 1u) || sc_index >= 0x1f00u) goto slow;")
	} else {
		emit("if (sc_index >= 0x1f00u) goto slow;")
	}
	// begin checks cpu->X as well as the cart, firmware and observers.
	// The saved cursor may itself be a ROM address outside the WRAM guard.
	emit("const uint16 sc_old_x = cpu->X;")
	emit("cpu->X = sc_index;")
	emit("struct Dsp1 *sc_device = sr_dsp1_project06_begin(cpu, 6);")
	emit("cpu->X = sc_old_x;")
	emit("if (!sc_device) goto slow;")

	// A REP after the command captures the entry C and V in packed P.
	// The optional CLC also changes packed C. ADC only changes the mirrors.
	emit("p = (uint8)((cpu->_flag_I << 2) | (v << 6) | c);")
	for j, d := range axes {
		emit("const unsigned sc_lo%d = %s(cpu, sc_index + 0x%02xu);", j, word(d.lo), d.lo)
		// A potentially overlapping read must see the STA before the shifts.
		if d.scratch+1 >= d.hi {
			emit("sr_sc_store(cpu, 0x%02xu, (uint16)sc_lo%d);", d.scratch, j)
		}
		emit("const unsigned sc_hi%d = %s(cpu, sc_index + 0x%02xu);", j, word(d.hi), d.hi)
		emit("const uint16 sc_axis%d = (uint16)((sc_hi%d << %d) | (sc_lo%d >> %d));", j, j, d.shift, j, 16-d.shift)
		// Elide an overwritten scratch value only if the next LDA cannot alias.
		if j != 0 || d.scratch != axes[1].scratch || d.scratch+1 >= axes[1].lo {
			emit("sr_sc_store(cpu, 0x%02xu, (uint16)(sc_lo%d << %d));", d.scratch, j, d.shift)
		}
	}
	if constant {
		emit("a = 0x%04xu; c = (sc_hi1 >> %d) & 1u;", third, 16-axes[1].shift)
	} else {
		emit("const unsigned sc_field = %s(cpu, sc_index + 0x%02xu) >> %d;", word(third), third, shift)
		emit("const unsigned sc_sum = sc_field + 0x%04xu;", bias)
		emit("p &= (uint8)~1u; c = sc_sum >> 16;")
		emit("v = (((sc_field ^ sc_sum) & (0x%04xu ^ sc_sum)) >> 15) & 1u;", bias)
		emit("a = (uint16)(sc_sum ^ 0x%04xu);", mask)
	}
	emit("sr_dsp1_project06_submit(sc_device, sc_axis0, sc_axis1, a);")
	if clearWord {
		emit("sr_sc_store(cpu, 0x%02xu, 0);", clearAt)
	}
	emit("y = x; n = x >> 15; z = (x == 0);")
	emit("p = (uint8)(p | (n << 7) | (z << 1));")
	emit("}\n#else\ngoto slow;\n#endif")
	return b.String(), pos
}

// Apply the same byte-command, word-port and local access checks as the
// ordinary guarded transaction, independently of the arithmetic match.
func projectionPorts(sequence []*cpu65816.Instruction) bool {
	id := 0
	fresh := func() ir.Value { id++; return ir.Value{ID: id} }
	first := lowering.Lower(sequence[0], fresh)
	if len(first) != 2 {
		return false
	}
	cmd, ok := first[1].(ir.Write)
	if !ok || cmd.Width != 1 || !ir.DSP1DataPort(cmd.Seg) {
		return false
	}
	var payload []ir.Op
	for _, i := range sequence[1:] {
		payload = append(payload, lowering.Lower(i, fresh)...)
	}
	_, ok = ir.GuardedProjection(payload)
	return ok
}
