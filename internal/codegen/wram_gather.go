package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// WRAMGatherHelper returns zero before touching memory if any of its
// preconditions is false. The caller retains the normal instructions.
func (c *CompactCatalog) WRAMGatherHelper(p ir.WRAMGather, body [][]ir.Op) string {
	var b strings.Builder
	b.WriteString(`
#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_FAST_BUS > 1 && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && !defined(SNESRECOMP_FAST_BUS_IMPLEMENTATION)
    if (!state->ram || state->emulation || state->x_flag != 1 || (state->X | state->Y) > 255) return 0;
`)
	fmt.Fprintf(&b, "    if (state->D > %du) return 0;\n", p.MaxD)
	if p.FullBank {
		b.WriteString("    if ((state->DB & 0xfeu) != 0x7eu) return 0;\n")
	}
	if p.LowBank {
		b.WriteString("    if (state->DB & 0x40u) return 0;\n")
	}
	if p.Binary {
		b.WriteString("    if (state->_flag_D) return 0;\n")
	}
	fmt.Fprintf(&b, "    if (!sr_unobserved_wram(%d)) return 0;\n", p.Math)
	if p.Math > 0 {
		b.WriteString("    uint8 multiplicand = 0; uint16 product = 0;\n")
	}
	// Both the register emitter (cpu) and the checked memory emitter
	// (real) use the local copy. WRAM itself remains live and ordered.
	b.WriteString(`
    CpuState tmp, *cpu = &tmp, *real = &tmp;
    cpu->ram = state->ram; cpu->D = state->D; cpu->DB = state->DB;
    cpu->emulation = 0;
    cpu->A = state->A; cpu->X = state->X; cpu->Y = state->Y;
    cpu->P = state->P; cpu->m_flag = state->m_flag; cpu->x_flag = 1;
    cpu->_flag_N = state->_flag_N; cpu->_flag_Z = state->_flag_Z;
    cpu->_flag_C = state->_flag_C; cpu->_flag_V = state->_flag_V;
    cpu->_flag_D = state->_flag_D; cpu->_flag_I = state->_flag_I;
`)
	if p.Pointers > 0 {
		b.WriteString("    const unsigned base = (real->DB & 1u) << 16;\n")
	}
	if p.Binary {
		b.WriteString("    cpu->_flag_D = 0;\n")
	}
	for _, ops := range body {
		b.WriteString("    {\n")
		for _, raw := range ir.CanonicalValues(ops) {
			var lines []string
			var err error
			switch v := raw.(type) {
			case ir.Read:
				if p.Math != 0 && v.Seg.Kind == ir.AbsoluteBank && (v.Seg.Offset == 0x4216 || v.Seg.Offset == 0x4217) {
					fmt.Fprintf(&b, "    %s %s = (%s)(product >> %d);\n", ctype(v.Width), valueName(v.Out), ctype(v.Width), 8*(v.Seg.Offset-0x4216))
					continue
				}
				if v.Seg.Kind == ir.DPIndirect {
					add := ""
					if v.Seg.Index != nil {
						add = " + " + regName(*v.Seg.Index)
					}
					fmt.Fprintf(&b, "    unsigned ptr%s = base + sr_read_wram16(real, real->D + %du)%s;\n", valueName(v.Out), v.Seg.Offset, add)
					expr := "real->ram[ptr" + valueName(v.Out) + " & 0x1ffffu]"
					if v.Width == 2 {
						expr += " | (real->ram[(ptr" + valueName(v.Out) + " + 1u) & 0x1ffffu] << 8)"
					}
					fmt.Fprintf(&b, "    %s %s = %s;\n", ctype(v.Width), valueName(v.Out), expr)
					continue
				}
				lines, err = decisionInstruction([]ir.Op{raw}, 0, 1, "", true, p.FullBank)
			case ir.Write:
				if p.Math != 0 && v.Seg.Kind == ir.AbsoluteBank && (v.Seg.Offset == 0x4202 || v.Seg.Offset == 0x4203) {
					if v.Seg.Offset == 0x4202 {
						fmt.Fprintf(&b, "    multiplicand = (uint8)%s;\n", valueName(v.Src))
					}
					if v.Width == 2 || v.Seg.Offset == 0x4203 {
						fmt.Fprintf(&b, "    product = (uint16)(multiplicand * (uint8)(%s >> %d));\n", valueName(v.Src), 8*(v.Width-1))
					}
					continue
				}
				lines, err = decisionInstruction([]ir.Op{raw}, 0, 1, "", true, p.FullBank)
			case ir.IncMem:
				lines, err = decisionInstruction([]ir.Op{raw}, 0, 1, "", true, p.FullBank)
			default:
				lines, err = EmitOperation(nil, raw)
			}
			if err != nil {
				return ""
			}
			for _, line := range lines {
				fmt.Fprintf(&b, "    %s\n", line)
			}
		}
		b.WriteString("    }\n")
	}
	if p.Math != 0 {
		fmt.Fprintf(&b, "    sr_commit_multiply(multiplicand, product, %du);\n", p.Math)
	}
	b.WriteString(`
    state->A = cpu->A; state->X = cpu->X; state->Y = cpu->Y;
    state->P = cpu->P; state->m_flag = cpu->m_flag;
    state->_flag_N = cpu->_flag_N; state->_flag_Z = cpu->_flag_Z;
    state->_flag_C = cpu->_flag_C; state->_flag_V = cpu->_flag_V;
    state->_flag_D = cpu->_flag_D; state->_flag_I = cpu->_flag_I;
    return 1;
#else
    (void)state;
    return 0;
#endif
`)
	name := compactSymbol("gather", "int(CpuState *state)\n"+b.String())
	return c.defineHelper(name, "int", "CpuState *state", b.String(), "SNESRECOMP_GATHER_ATTRIBUTES")
}
