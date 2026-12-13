package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Share the arithmetic only. Address calculations, reads, register writes and
// flags outside the ALU operation stay in their original order. Carry-only
// operations have distinct semantics and cannot use the result-producing form.
func sharePackedALU(op ir.Alu) bool {
	return op.Out != nil && (op.Width == 1 || op.Width == 2) && (op.Kind == ir.Add || op.Kind == ir.Sub)
}

func packedALUName(op ir.Alu) string {
	return fmt.Sprintf("sr_packed_%s%d", op.Kind, op.Width*8)
}

func packedALUCall(op ir.Alu) []string {
	return []string{fmt.Sprintf("%s %s = %s(cpu, %s, %s);", ctype(op.Width), valueName(*op.Out), packedALUName(op), valueName(op.LHS), valueName(op.RHS))}
}

// Only expose the helpers to other translation units when native calls use them.
func writePackedALU(h, c *strings.Builder, placeHelpers bool) {
	if placeHelpers {
		c.WriteString("\n#ifndef SNESRECOMP_HOT_PACKED_HELPER\n#define SNESRECOMP_HOT_PACKED_HELPER(name)\n#endif\n")
	}
	storage := ""
	if h == nil {
		storage = "static "
	}
	for _, kind := range []ir.AluKind{ir.Add, ir.Sub} {
		for _, width := range []int{1, 2} {
			result := ir.Value{ID: 2}
			op := ir.Alu{Kind: kind, Width: width, LHS: ir.Value{ID: 0}, RHS: ir.Value{ID: 1}, Out: &result}
			if h != nil {
				fmt.Fprintf(h, "%s %s(CpuState *cpu, uint16 lhs, uint16 rhs);\n", ctype(width), packedALUName(op))
			}
			if placeHelpers {
				fmt.Fprintf(c, "\nSNESRECOMP_HOT_PACKED_HELPER(%s)", packedALUName(op))
			}
			fmt.Fprintf(c, "\n%sNOINLINE %s %s(CpuState *cpu, uint16 %s, uint16 %s) {\n", storage, ctype(width), packedALUName(op), valueName(op.LHS), valueName(op.RHS))
			for _, line := range emitALU(op) {
				fmt.Fprintf(c, "    %s\n", line)
			}
			fmt.Fprintf(c, "    return %s;\n}\n", valueName(result))
		}
	}
}
