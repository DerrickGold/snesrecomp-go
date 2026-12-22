// Package status models masked 65C816 status updates independently of
// instruction decoding and IR lowering.
package status

// Update clears the selected bits for REP and sets them for SEP.
type Update struct {
	Mask byte
	Set  bool
}

func (s Update) Apply(p byte) byte {
	if s.Set {
		return p | s.Mask
	}
	return p &^ s.Mask
}

func (s Update) NarrowsIndex() bool { return s.Set && s.Mask&0x10 != 0 }

// Widths updates the native-mode M and X bits. The caller owns accumulator
// packing, index truncation and any other status effects.
func (s Update) Widths(m, x uint8) (uint8, uint8) {
	p := s.Apply(m<<5 | x<<4)
	return p >> 5 & 1, p >> 4 & 1
}

// REPSEPWidths applies only immediate REP/SEP changes. Other instructions,
// including PLP and RTI, are left to the caller's control-flow analysis.
func REPSEPWidths(opcode, mask byte, m, x uint8) (uint8, uint8) {
	if opcode != 0xc2 && opcode != 0xe2 {
		return m, x
	}
	return Update{Mask: mask, Set: opcode == 0xe2}.Widths(m, x)
}
