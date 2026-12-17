package codegen

import (
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Emit the original stack, transfer and index operations in one native
// body. Stack accesses remain real guest bus operations, in particular
// when a callee changes the return cursor by writing to its stack.
func (c *CompactCatalog) IndexedCursor(b ir.FlowBlock) string {
	if !b.IndexedCursor() {
		return ""
	}
	var body strings.Builder
	for _, ins := range b.Instructions[:len(b.Instructions)-1] {
		body.WriteString("    {\n")
		for _, op := range ir.CanonicalValues(ins) {
			code, err := EmitOperation(nil, op)
			if err != nil || len(code) == 0 {
				return ""
			}
			body.WriteString("      " + strings.Join(code, "\n      ") + "\n")
		}
		body.WriteString("    }\n")
	}
	name := c.helper("indexed_cursor", "void", "CpuState *cpu", body.String())
	c.NoteSemantic("INDEXED_CURSOR", b.PC)
	return name + "(cpu);"
}
