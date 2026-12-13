package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// compactNZ operates on the surviving IR, after flag liveness. A write
// with proven width must retain that width even if the live M bit differs.
// Only combine an adjacent, live-M accumulator write of the very same value.
func compactNZ(ops []ir.Op) (string, int) {
	if len(ops) == 0 {
		return "", 0
	}
	index, prefix := 0, ""
	if write, ok := ops[0].(ir.WriteReg); ok {
		if len(ops) < 2 || write.Reg != ir.A || write.Width != 0 {
			return "", 0
		}
		flags, ok := ops[1].(ir.SetNZ)
		if !ok || flags.Src != write.Src {
			return "", 0
		}
		index, prefix = 1, "a_"
	}
	flags, ok := ops[index].(ir.SetNZ)
	if !ok || (flags.Width != 1 && flags.Width != 2) {
		return "", 0
	}
	return fmt.Sprintf("sr_compact_%snz%d(cpu, %s);", prefix, flags.Width*8, valueName(flags.Src)), index + 1
}

// Generate from the ordinary flag emitter so P and the separate flag bytes
// have the same semantics in native and packed code.
func writeCompactNZ(c *strings.Builder) {
	c.WriteString("\n#ifndef SNESRECOMP_COMPACT_NZ_ATTRIBUTES\n#define SNESRECOMP_COMPACT_NZ_ATTRIBUTES(name) NOINLINE\n#endif\n")
	for _, prefix := range []string{"a_", ""} {
		for _, width := range []int{1, 2} {
			name := fmt.Sprintf("sr_compact_%snz%d", prefix, width*8)
			fmt.Fprintf(c, "\nSNESRECOMP_COMPACT_NZ_ATTRIBUTES(%s)\nstatic void %s(CpuState *cpu, uint32 value) {\n", name, name)
			if prefix != "" {
				c.WriteString("    cpu_write_a_m(cpu, (uint16)value);\n")
			}
			for _, line := range setNZ(masked("value", width), width) {
				fmt.Fprintf(c, "    %s\n", line)
			}
			c.WriteString("}\n")
		}
	}
}
