package cpu65816

// NeedsExactClock reports whether a consumer that charges blocks a constant
// clock cost should settle its clock before this instruction runs. It is
// conservative and never resolves registers:
//
//   - CLI, SEI, PLP, RTI, WAI, STP, BRK, COP and XCE change or wait on the
//     interrupt state; MVN and MVP move a variable number of bytes anywhere.
//   - An absolute or long data address can reach a device: offsets $2000-$7FFF
//     in banks $00-$3F and $80-$BF (PPU, APU ports, CPU registers, DMA,
//     coprocessor registers and windows), or banks $70-$7D (cartridge RAM,
//     which a coprocessor may own). Indexed forms cover the base plus 255.
//   - Data through a pointer ((dp), [dp], (dp,x), (sr,s),y and their indexed
//     forms) can reach any address.
//
// Direct page and stack accesses are treated as WRAM: the consumer must check
// that D and S stay below $1F00 when it relies on this.
func NeedsExactClock(i *Instruction) bool {
	if i == nil {
		return true
	}
	s := opcodeTable[i.Opcode]
	switch s.mnemonic {
	case "CLI", "SEI", "PLP", "RTI", "WAI", "STP", "BRK", "COP", "XCE", "MVN", "MVP":
		return true
	case "JML", "JSL", "PEA", "PER", "BRL":
		return false
	case "JMP", "JSR":
		// Only the indirect forms read memory: the pointer.
		if s.mode != INDIR && s.mode != INDIRX {
			return false
		}
		return deviceRange(0, i.Operand&0xffff, 0)
	}
	switch s.mode {
	case ABS:
		return deviceRange(0, i.Operand&0xffff, 0)
	case ABSX, ABSY:
		return deviceRange(0, i.Operand&0xffff, 255)
	case LONG:
		return deviceRange(i.Operand>>16&0xff, i.Operand&0xffff, 0)
	case LONGX:
		return deviceRange(i.Operand>>16&0xff, i.Operand&0xffff, 255)
	case INDIR, INDIRX, INDIRY, INDIRLY, INDIRL, INDIRDPX, DPINDIR, STKIY:
		return true
	}
	return false
}

// deviceRange: bank 0 stands for any bank with I/O at $2000-$7FFF.
func deviceRange(bank, offset, span uint32) bool {
	if bank >= 0x70 && bank < 0x7e {
		return true
	}
	if bank&0x7f >= 0x40 {
		return false
	}
	return offset < 0x8000 && offset+span >= 0x2000
}
