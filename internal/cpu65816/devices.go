package cpu65816

// NeedsExactClock reports whether a consumer that charges blocks a constant
// clock cost should settle its clock before this instruction runs. Pass
// the M and X bits on entry, as for EstimateClocks.
//
//   - CLI, SEI, REP/SEP of I, PLP, RTI, WAI, STP, BRK, COP and XCE change or wait on the
//     interrupt state; MVN and MVP move a variable number of bytes anywhere.
//   - An absolute or long data address can reach a device: offsets $2000-$7FFF
//     in banks $00-$3F and $80-$BF (PPU, APU ports, CPU registers, DMA,
//     coprocessor registers and windows), or banks $70-$7D (cartridge RAM,
//     which a coprocessor may own). Include the last byte of a wide access
//     and the full range of the index, including a possible bank crossing.
//   - Data through a pointer ((dp), [dp], (dp,x), (sr,s),y and their indexed
//     forms) can reach any address.
//
// The consumer must keep D and S below $1F00 and exclude board-specific
// data bank mappings outside the normal I/O window for absolute operands.
func NeedsExactClock(i *Instruction, m, x uint8) bool {
	return needsExactClock(i, m, x, x == 0)
}

// NeedsExactClockLiveIndex uses the true operand width but allows all 16
// bits of the incoming X and Y values to participate in address formation.
// A block move may have advanced either beyond 255 in narrow index mode.
func NeedsExactClockLiveIndex(i *Instruction, m, x uint8) bool {
	return needsExactClock(i, m, x, true)
}

func needsExactClock(i *Instruction, m, x uint8, fullIndex bool) bool {
	if i == nil || m > 1 || x > 1 {
		return true
	}
	s := opcodeTable[i.Opcode]
	index := uint32(0xff)
	if fullIndex {
		index = 0xffff
	}
	last := uint32(1 - m) // offset of the last byte of the operand
	switch s.mnemonic {
	case "CLI", "SEI", "PLP", "RTI", "WAI", "STP", "BRK", "COP", "XCE", "MVN", "MVP":
		return true
	case "REP", "SEP":
		return i.Operand&0x04 != 0
	case "LDX", "LDY", "STX", "STY", "CPX", "CPY":
		last = uint32(1 - x)
	case "JML", "JSL", "PEA", "PER", "BRL":
		return false
	case "JMP", "JSR":
		// Indirect forms read a pointer, even if the jump itself is in ROM.
		switch s.mode {
		case INDIRX:
			return deviceRange(i.Address>>16, i.Operand, index+1)
		case INDIR:
			if i.Opcode == 0xdc { // JMP [abs] reads a 24-bit address
				return deviceRange(0, i.Operand, 2)
			}
			return deviceRange(0, i.Operand, 1)
		}
		return false
	}
	switch s.mode {
	case DPX, DPY:
		return 0x1eff+i.Operand+index+last >= 0x2000
	case ABS:
		return deviceRange(0, i.Operand, last)
	case ABSX, ABSY:
		return deviceRange(0, i.Operand, index+last)
	case LONG:
		return deviceRange(i.Operand>>16, i.Operand&0xffff, last)
	case LONGX:
		return deviceRange(i.Operand>>16, i.Operand&0xffff, index+last)
	case INDIR, INDIRX, INDIRY, INDIRLY, INDIRL, INDIRDPX, DPINDIR, STKIY:
		return true
	}
	return false
}

// Bank 0 stands for any data bank with I/O at $2000-$7FFF. A 16-bit
// index and a two-byte access can reach at most one additional bank.
func deviceRange(bank, offset, span uint32) bool {
	end := offset + span
	if deviceWindow(bank, offset, end) {
		return true
	}
	return end > 0xffff && deviceWindow((bank+1)&0xff, 0, end&0xffff)
}

func deviceWindow(bank, first, last uint32) bool {
	return bank >= 0x70 && bank < 0x7e ||
		bank&0x7f < 0x40 && first < 0x8000 && last >= 0x2000
}
