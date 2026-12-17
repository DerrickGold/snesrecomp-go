package emitter

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
)

// A two-instruction load/test self-loop has no changing CPU state or memory
// effect between repeated reads. Offer its TAKEN backedge to an optional host
// scheduler, retaining the original read, flags and branch. This is structural
// evidence of a poll, not proof that an interrupt writes the polled byte, nor
// permission to clear it. The runtime only offers whole WRAM reads; hardware
// ports (and their side effects/timing) need a separate contract.
func memoryPollWait(block *cfg.Block, taken decoder.DecodeKey) string {
	if taken != block.Entry || len(block.Instructions) != 2 {
		return ""
	}
	read, branch := block.Instructions[0].Instruction, block.Instructions[1].Instruction
	if branch.Mnemonic != "BEQ" && branch.Mnemonic != "BNE" && branch.Mnemonic != "BMI" && branch.Mnemonic != "BPL" {
		return ""
	}
	width := 2 - int(read.M&1)
	switch read.Mnemonic {
	case "LDA":
	case "LDX", "LDY":
		width = 2 - int(read.X&1)
	default:
		return ""
	}
	address := ""
	switch read.Mode {
	case cpu65816.DP:
		address = fmt.Sprintf("(uint32)(uint16)(cpu->D + 0x%02xu)", read.Operand)
	case cpu65816.ABS:
		address = fmt.Sprintf("(((uint32)cpu->DB << 16) | 0x%04xu)", read.Operand)
	case cpu65816.LONG:
		address = fmt.Sprintf("0x%06xu", read.Operand&0xffffff)
	default:
		return ""
	}
	return fmt.Sprintf("cpu_poll_wait(cpu, 0x%06xu, %s, %du); ", taken.PC&0xffffff, address, width)
}

// A CPX/BNE self-loop changes only comparison flags between reads. Its
// unchanged X supplies the expected upload token for the remote APU.
func apuPortComparePoll(block *cfg.Block, taken decoder.DecodeKey) string {
	if taken != block.Entry || len(block.Instructions) != 2 {
		return ""
	}
	read, branch := block.Instructions[0].Instruction, block.Instructions[1].Instruction
	width := 2 - int(read.X&1)
	if read.Mnemonic != "CPX" || read.Mode != cpu65816.ABS ||
		read.Operand < 0x2140 || read.Operand+uint32(width) > 0x2144 || branch.Mnemonic != "BNE" {
		return ""
	}
	return fmt.Sprintf(" && !cpu_poll_apu_port_x(cpu, 0x%06xu, 0x%04xu, %du)", taken.PC&0xffffff, read.Operand, width)
}

// An 8-bit absolute LDA/BNE self-loop can combine APU output polls if the
// runtime verifies that the data bank maps the address to the hardware latch.
func apuPortZeroPoll(block *cfg.Block, taken decoder.DecodeKey) string {
	if taken != block.Entry || len(block.Instructions) != 2 {
		return ""
	}
	read, branch := block.Instructions[0].Instruction, block.Instructions[1].Instruction
	if read.Mnemonic != "LDA" || read.Mode != cpu65816.ABS || read.M != 1 ||
		read.Operand < 0x2140 || read.Operand > 0x2143 || branch.Mnemonic != "BNE" {
		return ""
	}
	return fmt.Sprintf(" && !cpu_poll_apu_port_zero(cpu, 0x%06xu, 0x%04xu)", taken.PC&0xffffff, read.Operand)
}

// An accumulator-token upload may advance its verified byte loop at a taken
// compare backedge. The callback returns to the original compare either way.
func apuUploadPoll(block *cfg.Block, taken decoder.DecodeKey) string {
	if taken != block.Entry || len(block.Instructions) != 2 {
		return ""
	}
	read, branch := block.Instructions[0].Instruction, block.Instructions[1].Instruction
	if read.Mnemonic != "CMP" || read.Mode != cpu65816.ABS || read.M != 1 ||
		read.Operand < 0x2140 || read.Operand >= 0x2144 || branch.Mnemonic != "BNE" {
		return ""
	}
	return fmt.Sprintf("cpu_offer_apu_upload(cpu, 0x%06xu, 0x%04xu); ", taken.PC&0xffffff, read.Operand)
}

// Called only for a taken byte CMP/BNE self-edge accepted by apuUploadPoll.
// Recheck the final poll against the owner's proof. The runtime offers an
// installed packet hook itself, so never emit both offers on the same edge.
func iplStreamPoll(block *cfg.Block, code []instructionIR, opt FunctionOptions) string {
	p, ok := opt.IPLStreams[block.Entry]
	if !ok || block.Entry.X != 0 || !streamSite(block, code, opt, p.PollPC, p.Address) {
		return ""
	}
	if p.Limit != 0 {
		return fmt.Sprintf("cpu_offer_ipl_stream_limit(cpu, 0x%06xu, 0x%04xu, 0x%02xu, 0x%04xu, 0x%04xu); ",
			p.PollPC, p.Address, p.PointerDP, p.ReturnWord, p.Limit)
	}
	return fmt.Sprintf("cpu_offer_ipl_stream(cpu, 0x%06xu, 0x%04xu, 0x%02xu, 0x%04xu); ",
		p.PollPC, p.Address, p.PointerDP, p.ReturnWord)
}

func streamSite(block *cfg.Block, code []instructionIR, opt FunctionOptions, pc uint32, address uint16) bool {
	if pc != block.Entry.PC || address != 0x2140 ||
		opt.RegionWrapper != nil || opt.TailCallPC != nil || opt.EntrySOffset != 0 ||
		opt.HLEFunction != "" || opt.HLEFunctionIf.Function != "" ||
		len(code) != 2 || spanBoundary(code, opt) {
		return false
	}
	read := block.Instructions[0].Instruction
	return read.Address == pc && read.Operand == uint32(address)
}

// Only replace the ordinary CPX service at the taken retry. The runtime
// delegates exactly once on decline and the scalar success edge stays live.
func wordStreamPoll(block *cfg.Block, code []instructionIR, opt FunctionOptions) string {
	p, ok := opt.WordStreams[block.Entry]
	if !ok || block.Entry.M != 0 || block.Entry.X != 1 ||
		p.TraceCount == 0 || int(p.TraceCount) > len(p.TracePC) ||
		!streamSite(block, code, opt, p.PollPC, p.Address) {
		return ""
	}
	pcs := make([]string, p.TraceCount)
	for i, pc := range p.TracePC[:p.TraceCount] {
		pcs[i] = fmt.Sprintf("0x%06xu", pc)
	}
	return fmt.Sprintf(" && !cpu_offer_apu_word_stream(cpu, 0x%06xu, 0x%04xu, 0x%02xu, 0x%02xu, %du, ((const uint32[]){%s}))",
		p.PollPC, p.Address, p.PointerDP, p.CounterDP, p.TraceCount, strings.Join(pcs, ", "))
}
