package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// GuardedClockToken is shared by literal checkpoints and packed entries.
// The input is a side-effect-free expression with a conservative exact bit.
// Discharge only that bit, preserving the PC and all seven cost bits.
func GuardedClockToken(inputs uint8, token, limit string) string {
	if inputs == 0 || inputs & ^uint8(ir.ClockA|ir.ClockX|ir.ClockY|ir.ClockD|ir.ClockDB) != 0 {
		return token
	}
	var tests, terms []string
	if inputs&ir.ClockDB != 0 {
		tests = append(tests, "(cpu->DB & 0x7fu) < 0x40u")
	}
	for _, r := range []struct {
		bit  uint8
		name string
	}{{ir.ClockD, "D"}, {ir.ClockX, "X"}, {ir.ClockY, "Y"}, {ir.ClockA, "A"}} {
		if inputs&r.bit != 0 {
			terms = append(terms, "(uint32)cpu->"+r.name)
		}
	}
	if len(terms) > 0 {
		tests = append(tests, strings.Join(terms, " + ")+" <= "+limit)
	}
	return token + " & ((" + strings.Join(tests, " && ") + ") ? 0x7fffffffu : 0xffffffffu)"
}

// Guarded stream edges get a distinct handler. Thresholds are ordinary
// packed operands, so they participate in narrowing and constant folding.
// The original graph, record names and traversal order stay unchanged.
func guardPackedEdge(op CompactRunOp, g ir.ClockGuard) CompactRunOp {
	operand := fmt.Sprintf("_operand%d", op.enters-1)
	limit := fmt.Sprintf("_operand%d", len(op.args))
	if g.Inputs&^ir.ClockDB != 0 {
		op.args = append(op.args, compactRunArg{2, uint32(g.Limit)})
	}
	op.body = strings.Replace(op.body, operand, GuardedClockToken(g.Inputs, operand, limit), 1)
	op.key = compactSymbol("edge", op.body)
	return op
}
