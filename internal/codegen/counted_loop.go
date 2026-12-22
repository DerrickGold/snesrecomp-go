package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	guestvalue "github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

// CountedLoopHelper is shared by native blocks and guarded packed streams.
// Compute the exact trip count modulo the guest index width. A power-of-two
// step can reach only one residue class. Reject all others before writing.
func (c *CompactCatalog) CountedLoopHelper(p *ir.CountedLoop, lastPC uint32, heads ...uint32) string {
	clocked := len(heads) != 0
	if clocked && (len(heads) != len(p.Nodes) || len(heads) > 8 || heads[len(heads)-1] != lastPC) {
		return ""
	}
	if p.Clock != nil {
		return c.clockCounterHelper(p, heads)
	}
	mode := "SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST"
	if clocked {
		mode = "(" + mode + " || (SNESRECOMP_BLOCK_CLOCK_LOOPS && SNESRECOMP_BLOCK_CLOCK_INLINE && SNESRECOMP_BLOCK_CLOCK_HINTS && SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_FULL && !SNESRECOMP_BLOCK_TRACE_AUX && !SNESRECOMP_REVERSE_DEBUG))"
	}
	var b strings.Builder
	b.WriteString(`
#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_FAST_BUS > 1 && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && !SNESRECOMP_WATCHDOG && !SNESRECOMP_COUNT_WATCHDOG_HEADERS && !defined(SNESRECOMP_FAST_BUS_IMPLEMENTATION) && ` + mode + `
    CpuState *real = cpu;
`)
	fmt.Fprintf(&b, "    if (cpu->emulation || !cpu->ram || cpu->m_flag != %d || cpu->x_flag != %d) return 0;\n", p.M, p.X)
	if p.Memory.Binary {
		b.WriteString("    if (cpu->_flag_D) return 0;\n")
	}
	if p.Memory.FullBank {
		b.WriteString("    if (cpu->DB != 0x7eu) return 0;\n")
	} else if p.Memory.CheckDB {
		b.WriteString("    if ((cpu->DB & 0x40u) && cpu->DB != 0x7eu) return 0;\n")
	}
	if p.X == 1 {
		b.WriteString("    if ((cpu->X | cpu->Y) > 255u) return 0;\n")
	}
	mask, accumulatorMask := int(guestvalue.Mask(ir.IndexWidth(p.X))), int(guestvalue.Mask(ir.AccumulatorWidth(p.M)))
	// The address index always uses X width, even when A is the
	// counter. Its high byte is not part of an 8-bit countdown.
	counterMask := mask
	value := regName(p.Counter)
	if p.Counter == ir.A {
		if p.Fill == nil || p.Fill.FromA || !p.Negative {
			return ""
		}
		counterMask = accumulatorMask
		if p.M == 1 {
			value = lowByte(value)
		}
	}
	stride := p.Delta
	diff := fmt.Sprintf("(%du - %s)", p.Limit, value)
	if stride < 0 {
		stride = -stride
		diff = fmt.Sprintf("(%s - %du)", value, p.Limit)
	}
	if p.Negative {
		fmt.Fprintf(&b, "    if (%s > %du) return 0;\n    unsigned count = %s / %du + 1u;\n", value, counterMask/2, value, stride)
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
	if clocked {
		// No failing speculation or observer is allowed after reservation.
		// On partial success, execute the authorized prefix and let the
		// normal root marker retire the last pending conditional backedge.
		b.WriteString("#if SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_FULL\n    static const uint32 heads[] = {")
		for _, pc := range heads {
			if pc > 0xffffff {
				return ""
			}
			fmt.Fprintf(&b, "0x%06Xu,", pc)
		}
		fmt.Fprintf(&b, `};
    unsigned requested = count;
    count = sr_clock_try_loop(real, heads, %du, count);
    if (!count) return 0;
    const int complete = count == requested;
#endif
`, len(heads))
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
				fmt.Fprintf(&b, "        %s = (%s)(%s + ((int)count * (%d)));\n", regName(reg), ctype(ir.IndexWidth(p.X)), regName(reg), d)
			}
		}
		if p.Counter == ir.A {
			result := fmt.Sprintf("(uint16)(cpu->A - count * %du)", stride)
			if p.M == 1 {
				result = preserveHigh("cpu->A", result)
			}
			fmt.Fprintf(&b, "        cpu->A = %s;\n", result)
		}
	} else {
		b.WriteString("        do {\n")
		for i, ins := range p.Body {
			if i == p.Step && i == len(p.Body)-1 {
				// The preflight proved the counter width and that no
				// later iteration observes the intermediate N/Z.
				fmt.Fprintf(&b, "          %s = (%s)(%s + (%d));\n", value, ctype(ir.IndexWidth(p.X)), value, p.Delta)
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
		fmt.Fprintf(&b, "        cpu->_flag_N = (%s > %du); cpu->_flag_Z = (%s == 0);\n", value, counterMask/2, value)
	}
	b.WriteString(CommitState(p.State.Commit[0].After))
	b.WriteString("      }\n")
	if clocked {
		b.WriteString("#if SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_FULL\n    return complete;\n#else\n")
	}
	fmt.Fprintf(&b, "    cpu_trace_block(real, 0x%06Xu);\n    return 1;\n", lastPC)
	if clocked {
		b.WriteString("#endif\n")
	}
	b.WriteString("#else\n    (void)cpu; return 0;\n#endif")
	return c.helper("counted_loop", "int", "CpuState *cpu", b.String())
}
