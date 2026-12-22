package cpu65816

import "testing"

func TestREPSEPWidthsIgnoresOtherOpcodes(t *testing.T) {
	for op := range 256 {
		if op == 0xc2 || op == 0xe2 {
			continue
		}
		i := Instruction{Opcode: byte(op), Operand: 0x30}
		for mx := range uint8(4) {
			m, x := i.REPSEPWidths(mx>>1, mx&1)
			if m != mx>>1 || x != mx&1 {
				t.Fatalf("opcode %02x changed MX %d to M%dX%d", op, mx, m, x)
			}
		}
	}
}

func TestDispatchWidths(t *testing.T) {
	for mx := range uint8(4) {
		for mask := range 256 {
			i := Instruction{M: mx >> 1, X: mx & 1, DispatchSEP: byte(mask)}
			m, x := i.DispatchWidths()
			if m != i.M|byte(mask>>5&1) || x != i.X|byte(mask>>4&1) {
				t.Fatalf("MX %d SEP %02x gave M%dX%d", mx, mask, m, x)
			}
			i.DispatchTerminal = true
			if m, x := i.DispatchWidths(); m != 1 || x != 1 {
				t.Fatalf("terminal MX %d SEP %02x gave M%dX%d", mx, mask, m, x)
			}
		}
	}
}
