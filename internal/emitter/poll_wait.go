package emitter

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// memoryPollRead proves the read executed on the taken wait edge. Besides a
// simple self-loop, admit LDA/CMP #value/BNE and a two-block version that
// first exits on zero. In the latter the compare must have no other entry,
// and both exit tests must go to the same successor. No flags, reads or
// branches are removed. The host decides whether to yield on a WRAM poll.
func memoryPollRead(g *cfg.Graph, block *cfg.Block, taken decoder.DecodeKey) *cpu65816.Instruction {
	tail := block.Instructions
	if len(tail) < 2 {
		return nil
	}
	branch := block.Last().Instruction
	if block.Entry == taken && len(tail) == 2 {
		switch branch.Mnemonic {
		case "BEQ", "BNE", "BMI", "BPL":
			return tail[0].Instruction
		}
		return nil
	}
	cmp := tail[len(tail)-2].Instruction
	if branch.Mnemonic != "BNE" || cmp.Mnemonic != "CMP" || cmp.Mode != cpu65816.IMM {
		return nil
	}
	head := block
	if block.Entry == taken {
		if len(tail) != 3 {
			return nil
		}
	} else {
		head = g.Blocks[taken]
		if head == nil || len(tail) != 2 || len(head.Instructions) != 2 ||
			head.Last().Instruction.Mnemonic != "BEQ" || block.Entry == g.Entry ||
			len(block.Predecessors) != 1 || block.Predecessors[0] != taken ||
			len(head.Successors) != 2 || head.Successors[0] != block.Entry ||
			len(block.Successors) != 2 || head.Successors[1] != block.Successors[0] {
			return nil
		}
	}
	read := head.Instructions[0].Instruction
	if read.Mnemonic != "LDA" || read.M != cmp.M {
		return nil
	}
	return read
}

// The runtime accepts only whole WRAM reads. MMIO needs a separate contract.
func memoryPollWait(g *cfg.Graph, block *cfg.Block, taken decoder.DecodeKey) string {
	read := memoryPollRead(g, block, taken)
	if read == nil {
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

// Keep candidate loops intact until the final IR proof, including when
// the surrounding routine is promoted.
func accumulatorWait(block *cfg.Block, taken decoder.DecodeKey) bool {
	if taken != block.Entry || len(block.Instructions) != 2 {
		return false
	}
	read, branch := block.Instructions[0].Instruction, block.Instructions[1].Instruction
	addr := read.Operand & 0xffff
	return read.Mnemonic == "CMP" && read.Mode == cpu65816.LONG && read.Operand&0x400000 == 0 &&
		addr >= 0x2140 && addr <= 0x2142+uint32(read.M&1) &&
		(branch.Mnemonic == "BEQ" || branch.Mnemonic == "BNE")
}

func apuAccumulatorPoll(block *cfg.Block, taken decoder.DecodeKey, code []instructionIR) string {
	if !accumulatorWait(block, taken) || len(code) != 2 || dispatchBoundary(code[0]) || dispatchBoundary(code[1]) {
		return ""
	}
	read, ok := ir.AccumulatorPoll(code[0].ops, code[1].ops)
	if !ok || read.Width != 2-int(taken.M&1) {
		return ""
	}
	changed := code[1].ops[0].(ir.CondBranch).TakeIf == 1
	return fmt.Sprintf(" && !cpu_poll_apu_port_a(cpu, 0x%06xu, 0x%04xu, %du, %t)", taken.PC&0xffffff, read.Seg.Offset, read.Width, changed)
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
