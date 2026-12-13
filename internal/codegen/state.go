package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Only preflighted scalar code can see this state. Unused fields have no
// real CPU loads. The guarding branch has established fixed widths and
// binary mode for any arithmetic in the region.
func BeginState(inputs ir.ContinuationState, m, x string) string {
	var init []string
	for _, r := range wholeFields {
		if inputs.Has(r) {
			field := strings.TrimPrefix(regName(r), "cpu->")
			init = append(init, "."+field+" = real->"+field)
		}
	}
	init = append(init, ".m_flag = "+m, ".x_flag = "+x)
	return fmt.Sprintf("      { struct { uint16 A, X, Y; uint8 P, _flag_N, _flag_Z, _flag_C, _flag_V, m_flag, x_flag, _flag_D; } state = { %s }, *cpu = &state;\n", strings.Join(init, ", "))
}

func CommitState(outputs ir.ContinuationState) string {
	var b strings.Builder
	for _, r := range wholeFields {
		if outputs.Has(r) {
			field := strings.TrimPrefix(regName(r), "cpu->")
			fmt.Fprintf(&b, "          real->%s = cpu->%s;\n", field, field)
		}
	}
	return b.String()
}
