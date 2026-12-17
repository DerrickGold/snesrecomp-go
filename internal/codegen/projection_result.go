package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Keep the entire instruction containing a device read on the real CPU.
// This preserves temporaries spanning the read (e.g. ADC), publishes state
// before the call, and reloads the next local segment after the call.
func (c *CompactCatalog) ProjectionResultHelper(p *ir.ProjectionResult) string {
	var b strings.Builder
	b.WriteString(`
#if SNESRECOMP_COMPACT_SHIPPING && SNESRECOMP_FAST_BUS > 1 && !SNESRECOMP_TRACE && !SNESRECOMP_TRACE_RECORDER && !SNESRECOMP_WATCHDOG && !SNESRECOMP_COUNT_WATCHDOG_HEADERS && !defined(SNESRECOMP_FAST_BUS_IMPLEMENTATION) && SNESRECOMP_BLOCK_TRACE_MODE == SNESRECOMP_BLOCK_TRACE_LATEST
    CpuState *real = cpu;
    if (real->emulation || !real->ram || real->m_flag || real->x_flag || real->_flag_D || !sr_unobserved_wram(0)) return 0;
`)
	if p.CheckDB {
		b.WriteString("    if (real->DB & 0x60u) return 0;\n")
	}
	if guard := WRAMGuards(p.Memory, 0); guard != "" {
		fmt.Fprintf(&b, "    if (%s) return 0;\n", guard)
	}
	fmt.Fprintf(&b, "    cpu_trace_block(real, 0x%06Xu);\n", p.PC)
	const all = ^ir.ContinuationState(0)
	local := false
	flush := func() {
		if local {
			b.WriteString(CommitState(all))
			b.WriteString("      }\n")
			local = false
		}
	}
	for _, ins := range p.Body {
		ops := ir.CanonicalValues(ins)
		device := false
		for _, raw := range ops {
			if _, ok := raw.(ir.DSP1ProjectionRead); ok {
				device = true
			}
		}
		if device {
			flush()
		} else if !local {
			b.WriteString(BeginState(all, "0", "0"))
			local = true
		}
		b.WriteString("        {\n")
		for _, raw := range ops {
			var lines []string
			var err error
			if port, ok := raw.(ir.DSP1ProjectionRead); ok {
				lines, err = emitDSP1ProjectionRead(port)
			} else {
				lines, err = WRAMInstruction([]ir.Op{raw}, 0, 0)
			}
			if err != nil {
				return ""
			}
			fmt.Fprintf(&b, "          %s\n", strings.Join(lines, "\n          "))
		}
		b.WriteString("        }\n")
	}
	flush()
	b.WriteString("    return 1;\n#else\n    (void)cpu; return 0;\n#endif")
	return c.helper("projection_result", "int", "CpuState *cpu", b.String())
}
