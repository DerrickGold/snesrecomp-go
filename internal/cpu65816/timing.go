package cpu65816

// ClockEstimate describes one instruction in SNES master clocks. Apply the
// nonzero adjustments using the state at the start of the instruction.
type ClockEstimate struct {
	Base       uint32 // Includes instruction fetches and estimated data transfers.
	DirectPage uint32 // Add when the low byte of D is nonzero.
	IORebate   uint32 // Subtract when (DB & 0x7f) < 0x40.
	Taken      uint32 // Add for a conditional transfer away from fallthrough.
	Stop       bool   // End the linear estimate and resume at the actual successor.
	Uncertain  bool   // Possible page penalty, variable duration or invalid input.
}

// MatchesWidth checks the encoded length only. The execution semantics
// and timing of a fixed-length instruction may still vary by width.
func (i *Instruction) MatchesWidth(m, x uint8) bool {
	return i != nil && m <= 1 && x <= 1 && i.Length == opcodeTable[i.Opcode].instructionLength(m, x)
}

// EstimateClocks reproduces the host cadence probe's native-mode estimate
// (timing.py and measure). Pass the M and X bits before execution, updating
// them after REP and SEP. The opcode determines the original instruction
// shape even when later passes have annotated or rewritten the decoded IR.
//
// The model charges six clocks per CPU tick and two more per fetched or
// transferred byte. Only selected absolute operations receive an I/O rebate,
// based on the encoded operand before indexing. It does not resolve the
// effective bus address, FastROM, DMA, interrupt latency or device waits.
// Uncertain marks specific residual costs, not an accuracy guarantee.
func EstimateClocks(i *Instruction, m, x uint8) ClockEstimate {
	if i == nil || m > 1 || x > 1 {
		return ClockEstimate{Stop: true, Uncertain: true}
	}
	s := opcodeTable[i.Opcode]
	op, mode := s.mnemonic, s.mode
	ticks := uint32(baseTicks[i.Opcode])
	var c ClockEstimate
	var bus uint32
	switch mode {
	case DP, DPX, DPY, DPINDIR, INDIRDPX, INDIRY, INDIRL, INDIRLY:
		c.DirectPage = 6
	}

	// Count data bytes separately from instruction fetches. Memory
	// read-modify-write operations transfer the operand twice.
	var transfers uint32
	width := uint32(2 - m)
	absoluteIO := false
	switch op {
	case "ADC", "AND", "BIT", "CMP", "EOR", "LDA", "ORA", "SBC", "STA", "STZ":
		transfers = 1
		absoluteIO = mode == ABS || mode == ABSX || mode == ABSY
	case "LDX", "LDY", "STX", "STY", "CPX", "CPY":
		transfers = 1
		width = uint32(2 - x)
	case "TRB", "TSB", "INC", "DEC", "LSR", "ASL", "ROL", "ROR":
		if mode != ACC {
			transfers = 2
		}
	case "PHA", "PLA":
		ticks += width - 1
		bus = width
	case "PHX", "PLX", "PHY", "PLY":
		bus = uint32(2 - x)
		ticks += bus - 1
	case "PHD", "PLD", "PER", "PEA", "JSR", "RTS":
		bus = 2
	case "JSL", "RTL":
		bus = 3
	case "RTI":
		ticks++
		bus = 4
	case "PHB", "PLB", "PHK", "PLP", "PHP":
		bus = 1
	case "MVP", "MVN", "WAI", "STP":
		// One issue only. The repeat count or wait is external.
		c.Uncertain = true
	}

	if transfers != 0 {
		ticks += transfers * (width - 1)
		if mode != IMM {
			bus = transfers * width
		}
		switch mode {
		case DPINDIR, INDIRDPX, INDIRY, STKIY:
			bus += 2
		case INDIRLY, INDIRL:
			bus += 3
		}
		if transfers == 1 && op != "STA" && op != "STZ" && op != "STX" && op != "STY" &&
			(mode == INDIRY || mode == ABSX || mode == ABSY) {
			if x == 0 {
				ticks++
			} else {
				c.Uncertain = true // An 8-bit index may cross a page.
			}
		}
		if absoluteIO && i.Operand >= 0x2000 && i.Operand < 0x6000 {
			c.IORebate = 2 * bus
		}
	}

	switch op {
	case "BNE", "BEQ", "BCC", "BCS", "BMI", "BPL", "BVC", "BVS":
		c.Stop = true
		c.Taken = 6
	case "JSR", "JSL", "JMP", "BRA", "BRL", "RTI", "RTS", "RTL", "COP", "BRK", "WAI", "STP", "PLP", "XCE":
		c.Stop = true
	}
	c.Base = 6*ticks + 2*(uint32(s.instructionLength(m, x))+bus)
	return c
}

/*
The base tick counts below come from LakeSnes (https://github.com/angelo-wf/lakesnes)
via cyclesPerOpcode in snesrecomp runner/src/snes/interp816.c at 1782a77.

# MIT License

Copyright (c) 2021-2023 angelo_wf and contributors

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
*/
var baseTicks = [256]uint8{
	7, 6, 7, 4, 5, 3, 5, 6, 3, 2, 2, 4, 6, 4, 6, 5,
	2, 5, 5, 7, 5, 4, 6, 6, 2, 4, 2, 2, 6, 4, 7, 5,
	6, 6, 8, 4, 3, 3, 5, 6, 4, 2, 2, 5, 4, 4, 6, 5,
	2, 5, 5, 7, 4, 4, 6, 6, 2, 4, 2, 2, 4, 4, 7, 5,
	6, 6, 2, 4, 7, 3, 5, 6, 3, 2, 2, 3, 3, 4, 6, 5,
	2, 5, 5, 7, 7, 4, 6, 6, 2, 4, 3, 2, 4, 4, 7, 5,
	6, 6, 6, 4, 3, 3, 5, 6, 4, 2, 2, 6, 5, 4, 6, 5,
	2, 5, 5, 7, 4, 4, 6, 6, 2, 4, 4, 2, 6, 4, 7, 5,
	3, 6, 4, 4, 3, 3, 3, 6, 2, 2, 2, 3, 4, 4, 4, 5,
	2, 6, 5, 7, 4, 4, 4, 6, 2, 5, 2, 2, 4, 5, 5, 5,
	2, 6, 2, 4, 3, 3, 3, 6, 2, 2, 2, 4, 4, 4, 4, 5,
	2, 5, 5, 7, 4, 4, 4, 6, 2, 4, 2, 2, 4, 4, 4, 5,
	2, 6, 3, 4, 3, 3, 5, 6, 2, 2, 2, 3, 4, 4, 6, 5,
	2, 5, 5, 7, 6, 4, 6, 6, 2, 4, 3, 3, 6, 4, 7, 5,
	2, 6, 3, 4, 3, 3, 5, 6, 2, 2, 2, 3, 4, 4, 6, 5,
	2, 5, 5, 7, 5, 4, 6, 6, 2, 4, 4, 2, 8, 4, 7, 5,
}
