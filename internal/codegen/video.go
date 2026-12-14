package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Identical sequences share a single read-only table and call site helper.
// Keep the base wide until the runtime has excluded wrapping and non-WRAM.
func (c *CompactCatalog) PPUWriteHelper(p ir.PPUWriteRun) string {
	var body strings.Builder
	writePPUTable(&body, p)
	base := ppuBase(p.Direct, p.Index)
	fmt.Fprintf(&body, "    return sr_try_ppu_writes(cpu, %s, writes, %du);\n", base, len(p.Writes))
	return c.helper("ppu_writes", "int", "CpuState *cpu", body.String())
}

func writePPUTable(body *strings.Builder, p ir.PPUWriteRun) {
	body.WriteString("    static const SrPpuWrite writes[] = {\n")
	for _, w := range p.Writes {
		fmt.Fprintf(body, "        {0x%04xu, 0x%02xu, %t},\n", w.Offset, w.Port, w.Zero)
	}
	body.WriteString("    };\n")
}

func ppuBase(direct bool, index ir.Reg) string {
	base := "0u"
	if direct {
		base = "(unsigned)cpu->D"
	}
	if index != "" {
		base += " + " + regName(index)
	}
	return base
}
