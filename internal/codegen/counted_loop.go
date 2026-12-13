package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// CountedLoopHelper is shared by native blocks and guarded packed streams.
// Compute the exact trip count modulo the guest index width. A power-of-two
// step can reach only one residue class. Reject all others before writing.
func (c *CompactCatalog) CountedLoopHelper(p *ir.CountedLoop, lastPC uint32) string {
	var b strings.Builder
	b.WriteString(`
#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_FAST_BUS > 1 && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && !SNESRECOMP_WATCHDOG && !SNESRECOMP_COUNT_WATCHDOG_HEADERS && !defined(SNESRECOMP_FAST_BUS_IMPLEMENTATION) && SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST
    CpuState *real = cpu;
`)
	fmt.Fprintf(&b, "    if (cpu->emulation || !cpu->ram || cpu->m_flag != %d || cpu->x_flag != %d) return 0;\n", p.M, p.X)
	if p.Memory.Binary {
		b.WriteString("    if (cpu->_flag_D) return 0;\n")
	}
	if p.Memory.CheckDB {
		b.WriteString("    if (cpu->DB & 0x40u) return 0;\n")
	}
	if p.X == 1 {
		b.WriteString("    if ((cpu->X | cpu->Y) > 255u) return 0;\n")
	}
	mask := (1 << (8 * (2 - int(p.X)))) - 1
	value := regName(p.Counter)
	stride := p.Delta
	diff := fmt.Sprintf("(%du - %s)", p.Limit, value)
	if stride < 0 {
		stride = -stride
		diff = fmt.Sprintf("(%s - %du)", value, p.Limit)
	}
	if p.Negative {
		fmt.Fprintf(&b, "    if (%s > %du) return 0;\n    unsigned count = %s / %du + 1u;\n", value, mask/2, value, stride)
	} else {
		if stride > 1 {
			fmt.Fprintf(&b, "    if (%s & %du) return 0;\n", diff, stride-1)
		}
		fmt.Fprintf(&b, "    unsigned count = ((%s - 1u) & %du) / %du + 1u;\n", diff, mask, stride)
	}
	// A monotone span within the guest width is bounded by its endpoints.
	// Use a signed wide endpoint to reject downward wrap. Width, stride
	// and body limits in the IR keep the intermediate inside int32.
	for i, g := range p.Memory.Guards {
		limit := fmt.Sprintf("%du", g.Limit)
		if g.Direct {
			fmt.Fprintf(&b, "    if (cpu->D > %s) return 0;\n", limit)
			limit = "(" + limit + " - cpu->D)"
		}
		if g.Index == "" {
			continue
		}
		fmt.Fprintf(&b, "    const int first%d = (%s + (%d)) & %d;\n", i, regName(g.Index), g.Delta, mask)
		fmt.Fprintf(&b, "    if ((unsigned)first%d > %s) return 0;\n", i, limit)
		if d := p.Stride[g.Index]; d != 0 {
			fmt.Fprintf(&b, "    const int last%d = first%d + ((int)count - 1) * (%d);\n", i, i, d)
			fmt.Fprintf(&b, "    if ((unsigned)last%d > %du || (unsigned)last%d > %s) return 0;\n", i, mask, i, limit)
		}
	}
	b.WriteString(BeginState(p.State.Inputs, fmt.Sprint(p.M), fmt.Sprint(p.X)))
	if fill := p.Fill; fill != nil {
		index := *fill.Address.Index
		start := wramAddress(fill.Address)
		if p.Stride[index] < 0 {
			start = fmt.Sprintf("(%s - (count-1u)*%du)", start, fill.Width)
		}
		value := fmt.Sprint(fill.Byte)
		if fill.FromA {
			value = "(uint8)cpu->A"
		}
		fmt.Fprintf(&b, "        memset(real->ram + %s, %s, count * %du);\n", start, value, fill.Width)
		for _, reg := range []ir.Reg{ir.X, ir.Y} {
			if d := p.Stride[reg]; d != 0 {
				fmt.Fprintf(&b, "        %s = (%s)(%s + ((int)count * (%d)));\n", regName(reg), ctype(2-int(p.X)), regName(reg), d)
			}
		}
	} else {
		b.WriteString("        do {\n")
		for i, ins := range p.Body {
			if i == p.Step && i == len(p.Body)-1 {
				// The preflight proved the counter width and that no
				// later iteration observes the intermediate N/Z.
				fmt.Fprintf(&b, "          %s = (%s)(%s + (%d));\n", value, ctype(2-int(p.X)), value, p.Delta)
				continue
			}
			lines, err := WRAMInstruction(ins, p.M, p.X)
			if err != nil {
				return ""
			}
			fmt.Fprintf(&b, "          {\n            %s\n          }\n", strings.Join(lines, "\n            "))
		}
		b.WriteString("        } while (--count);\n")
	}
	if p.Step == len(p.Body)-1 {
		fmt.Fprintf(&b, "        cpu->_flag_N = (%s > %du); cpu->_flag_Z = (%s == 0);\n", value, mask/2, value)
	}
	b.WriteString(CommitState(p.State.Commit[0].After))
	fmt.Fprintf(&b, "      }\n    cpu_trace_block(real, 0x%06Xu);\n    return 1;\n#else\n    (void)cpu; return 0;\n#endif", lastPC)
	return c.helper("counted_loop", "int", "CpuState *cpu", b.String())
}
