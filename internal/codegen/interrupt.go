package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// InterruptHelper specializes a sequence of typed stack operations. The
// offsets are relative to the live S at this particular edge. Byte accesses
// keep unaligned stacks legal. The guard covers the entire sequence before
// the first change to WRAM or to a CPU register.
func (c *CompactCatalog) InterruptHelper(run ir.InterruptRun) string {
	var body strings.Builder
	emit := func(f string, a ...any) { fmt.Fprintf(&body, "    "+f+"\n", a...) }
	size := run.Bytes
	if run.RTI {
		size += 4
	}
	if run.Restore {
		emit("if (cpu->S >= 0x2000u - %du || !sr_interrupt_stack_ready(cpu)) return 0;", size)
		emit("const uint8 *s = cpu->ram + cpu->S;")
	} else {
		emit("if (cpu->S < %du || cpu->S >= 0x2000u || !sr_interrupt_stack_ready(cpu)) return 0;", size)
		emit("uint8 *s = cpu->ram + cpu->S;")
	}
	at := 0
	for _, step := range run.Stack {
		field := regName(step.Reg)
		if !step.Pull {
			if step.Reg == ir.P {
				emit("cpu_mirrors_to_p(cpu);")
			}
			if step.Width == 2 {
				emit("s[%d] = (uint8)(%s >> 8);", at, field)
				at--
			}
			emit("s[%d] = (uint8)%s;", at, field)
			at--
			continue
		}
		at++
		if !run.Restore {
			// PHK / PLB within a save. PLB defines live NZ and P.
			emit("cpu->DB = s[%d];", at)
			for _, line := range setNZ("cpu->DB", 1) {
				emit("%s", line)
			}
			continue
		}
		// All pulled NZ results are overwritten by PLP or RTI. PLP must
		// still narrow X and Y even if RTI restores a wider index mode.
		if step.Width == 2 {
			emit("%s = (uint16)(s[%d] | ((uint16)s[%d] << 8));", field, at, at+1)
			at++
		} else if step.Reg == ir.A {
			emit("cpu->A = (uint16)((cpu->A & 0xff00u) | s[%d]);", at)
		} else {
			emit("%s = s[%d];", field, at)
			if step.Reg == ir.P {
				emit("cpu_p_to_mirrors(cpu);")
			}
		}
	}
	if run.RTI {
		emit("cpu->P = s[%d];", at+1)
		emit("cpu_p_to_mirrors(cpu);")
		at += 4
	}
	emit("cpu->S = (uint16)(cpu->S + (%d));", at)
	emit("return 1;")
	return c.helper("interrupt", "int", "CpuState *cpu", body.String())
}
