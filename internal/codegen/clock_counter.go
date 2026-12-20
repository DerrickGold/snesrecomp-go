package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// clockCounterHelper has no untimed fast path. Each accepted lap, including
// an empty delay, needs the clock owner's PC history and event reservation.
// A short grant falls through to the original head with partial state.
func (c *CompactCatalog) clockCounterHelper(p *ir.CountedLoop, heads []uint32) string {
	if !c.ClockCounters || !c.ClockHints || len(heads) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`
#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_BLOCK_CLOCK_LOOPS && SNESRECOMP_BLOCK_CLOCK_INLINE && SNESRECOMP_BLOCK_CLOCK_HINTS && SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_FULL && !SNESRECOMP_BLOCK_TRACE_AUX && !SNESRECOMP_REVERSE_DEBUG && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && !SNESRECOMP_SEMANTIC_DISPATCH_TRACE && !SNESRECOMP_WATCHDOG && !SNESRECOMP_COUNT_WATCHDOG_HEADERS`)
	reserve := "sr_clock_try_loop"
	if p.Clock.VRAM {
		reserve = "sr_clock_try_vram"
		b.WriteString(" && SNESRECOMP_BLOCK_CLOCK_VRAM")
	}
	b.WriteString("\n    static const uint32 heads[] = {")
	for _, pc := range heads {
		if pc > 0xffffff {
			return ""
		}
		fmt.Fprintf(&b, "0x%06Xu,", pc)
	}
	fmt.Fprintf(&b, `};
    if (cpu->emulation || cpu->m_flag != %d || cpu->x_flag != %d) return 0;
`, p.M, p.X)
	if p.X == 1 {
		b.WriteString("    if ((cpu->X | cpu->Y) > 255u) return 0;\n")
	}
	width := 2 - int(p.X)
	if p.Counter == ir.A {
		width = 2 - int(p.M)
	}
	value := regName(p.Counter)
	mask := opMask(width)
	count := value
	op := "-"
	if p.Delta > 0 {
		count = "(0u - " + value + ")"
		op = "+"
	}
	fmt.Fprintf(&b, `    const unsigned trips = ((%s - 1u) & %su) + 1u;
    if (trips < 2u) return 0;
    const unsigned n = %s(cpu, heads, %du, trips);
    if (!n) return 0;
`, count, mask, reserve, len(heads))
	if s := p.Clock.Shift; s.Count > 0 {
		// Do not shift by the register width in C. At exactly that
		// point the result is zero but carry still holds the last bit.
		bits := s.Width * 8
		shift, carry := "<<", fmt.Sprintf("%du - bits", bits)
		if s.Kind == ir.LSR {
			shift, carry = ">>", "bits - 1u"
		}
		fmt.Fprintf(&b, `    const uint32 bits = (uint32)n * %du;
    const uint32 a = cpu->A & %su;
    cpu->_flag_C = bits <= %du && ((a >> (%s)) & 1u);
    const uint16 shifted = bits < %du ? (%s)(a %s bits) : 0u;
`, s.Count, opMask(s.Width), bits, carry, bits, ctype(s.Width), shift)
		out := "shifted"
		if s.Width == 1 {
			out = preserveHigh("cpu->A", out)
		}
		fmt.Fprintf(&b, "    cpu->A = %s;\n", out)
	}
	fmt.Fprintf(&b, "    const %s result = (%s)(%s %s n);\n", ctype(width), ctype(width), value, op)
	result := "result"
	if p.Counter == ir.A && width == 1 {
		result = preserveHigh(value, result)
	}
	fmt.Fprintf(&b, `    %s = %s;
    cpu->_flag_N = (result & %su) != 0;
    cpu->_flag_Z = result == 0;
    return n == trips;
#else
    (void)cpu; return 0;
#endif`, value, result, signBit(width))
	// Preserve the guarded pre-checkpoint position on both emission paths.
	return c.helper("counted_loop", "int", "CpuState *cpu", b.String())
}
