package cpu65816

import "github.com/DerrickGold/snesrecomp-go/internal/cpu65816/status"

// REPSEPWidths tracks only immediate status changes during a linear scan.
func (i *Instruction) REPSEPWidths(m, x uint8) (uint8, uint8) {
	return status.REPSEPWidths(i.Opcode, byte(i.Operand), m, x)
}

// DispatchWidths applies the collapsed dispatch's SEP mask. Terminal
// dispatches enter the handler with both widths narrow.
func (i *Instruction) DispatchWidths() (uint8, uint8) {
	if i.DispatchTerminal {
		return 1, 1
	}
	return status.Update{Mask: i.DispatchSEP, Set: true}.Widths(i.M&1, i.X&1)
}
