package emitter

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
)

func instructionOps(d *decoder.DecodedInstruction) []ir.Op {
	id := 0
	return lowering.Lower(d.Instruction, func() ir.Value { id++; return ir.Value{ID: id} })
}

// Use the same producer proof in pre-optimization barriers and emission.
// Bound this to candidate retry edges. The CFG still owns entry isolation.
func selfPoll(b *cfg.Block, taken decoder.DecodeKey) (ir.PollFact, bool) {
	if taken != b.Entry || len(b.Instructions) != 2 {
		return ir.PollFact{}, false
	}
	return ir.PollFacts(instructionOps(b.Instructions[0]), instructionOps(b.Instructions[1]))
}

func memoryPollRead(g *cfg.Graph, b *cfg.Block, taken decoder.DecodeKey) (ir.Read, bool) {
	tail := b.Instructions
	if taken == b.Entry && len(tail) == 2 {
		p, ok := selfPoll(b, taken)
		return p.Read, ok && !p.Compare
	}
	head := b
	if b.Entry == taken {
		if len(tail) != 3 {
			return ir.Read{}, false
		}
	} else {
		head = g.Blocks[taken]
		if head == nil || len(tail) != 2 || len(head.Instructions) != 2 || b.Entry == g.Entry ||
			len(b.Predecessors) != 1 || b.Predecessors[0] != taken ||
			len(head.Successors) != 2 || head.Successors[0] != b.Entry ||
			len(b.Successors) != 2 || head.Successors[1] != b.Successors[0] {
			return ir.Read{}, false
		}
		if br, ok := ir.BranchFacts(instructionOps(head.Last())); !ok || br != (ir.CondBranch{Flag: ir.ZF, TakeIf: 1}) {
			return ir.Read{}, false
		}
	}
	br, ok := ir.BranchFacts(instructionOps(b.Last()))
	if !ok || br != (ir.CondBranch{Flag: ir.ZF, TakeIf: 0}) {
		return ir.Read{}, false
	}
	cmp, ok := ir.CompareFacts(instructionOps(tail[len(tail)-2]))
	if !ok || !cmp.Immediate || cmp.Reg.Reg != ir.A || cmp.ALU.Omit != 0 {
		return ir.Read{}, false
	}
	p, ok := ir.PollFacts(instructionOps(head.Instructions[0]), instructionOps(b.Last()))
	return p.Read, ok && !p.Compare && p.Register == ir.A && p.Read.Width == cmp.ALU.Width
}

func memoryPollWait(g *cfg.Graph, b *cfg.Block, taken decoder.DecodeKey) string {
	read, ok := memoryPollRead(g, b, taken)
	if !ok {
		return ""
	}
	seg := read.Seg
	var address string
	switch seg.Kind {
	case ir.Direct:
		address = fmt.Sprintf("(uint32)(uint16)(cpu->D + 0x%02xu)", seg.Offset)
	case ir.AbsoluteBank:
		address = fmt.Sprintf("(((uint32)cpu->DB << 16) | 0x%04xu)", seg.Offset)
	case ir.Long:
		if seg.Bank == nil {
			return ""
		}
		address = fmt.Sprintf("0x%06xu", uint32(*seg.Bank)<<16|seg.Offset)
	default:
		return ""
	}
	return fmt.Sprintf("cpu_poll_wait(cpu, 0x%06xu, %s, %du); ", taken.PC&0xffffff, address, read.Width)
}

func accumulatorWait(block *cfg.Block, taken decoder.DecodeKey) bool {
	p, ok := selfPoll(block, taken)
	return ok && p.APU() && p.Compare && p.Register == ir.A && p.Read.Seg.Kind == ir.Long
}

func absoluteAPU(block *cfg.Block, taken decoder.DecodeKey) (ir.PollFact, bool) {
	p, ok := selfPoll(block, taken)
	return p, ok && p.APU() && p.Branch.TakeIf == 0 && p.Read.Seg.Kind == ir.AbsoluteBank
}

func apuAccumulatorPoll(block *cfg.Block, taken decoder.DecodeKey, code []instructionIR) string {
	if !accumulatorWait(block, taken) || len(code) != 2 || dispatchBoundary(code[0]) || dispatchBoundary(code[1]) {
		return ""
	}
	read, ok := ir.AccumulatorPoll(code[0].ops, code[1].ops)
	if !ok || read.Width != ir.AccumulatorWidth(taken.M&1) {
		return ""
	}
	changed := code[1].ops[0].(ir.CondBranch).TakeIf == 1
	return fmt.Sprintf(" && !cpu_poll_apu_port_a(cpu, 0x%06xu, 0x%04xu, %du, %t)", taken.PC&0xffffff, read.Seg.Offset, read.Width, changed)
}

// A CPX/BNE self-loop changes only comparison flags between reads. Its
// unchanged X supplies the expected upload token for the remote APU.
func apuPortComparePoll(block *cfg.Block, taken decoder.DecodeKey) string {
	p, ok := absoluteAPU(block, taken)
	if !ok || !p.Compare || p.Register != ir.X {
		return ""
	}
	return fmt.Sprintf(" && !cpu_poll_apu_port_x(cpu, 0x%06xu, 0x%04xu, %du)", taken.PC&0xffffff, p.Read.Seg.Offset, p.Read.Width)
}

// An 8-bit absolute LDA/BNE self-loop can combine APU output polls if the
// runtime verifies that the data bank maps the address to the hardware latch.
func apuPortZeroPoll(block *cfg.Block, taken decoder.DecodeKey) string {
	p, ok := absoluteAPU(block, taken)
	if !ok || p.Compare || p.Register != ir.A || p.Read.Width != 1 {
		return ""
	}
	return fmt.Sprintf(" && !cpu_poll_apu_port_zero(cpu, 0x%06xu, 0x%04xu)", taken.PC&0xffffff, p.Read.Seg.Offset)
}

// An accumulator-token upload may advance its verified byte loop at a taken
// compare backedge. The callback returns to the original compare either way.
func apuUploadPoll(block *cfg.Block, taken decoder.DecodeKey) string {
	p, ok := absoluteAPU(block, taken)
	if !ok || !p.Compare || p.Register != ir.A || p.Read.Width != 1 {
		return ""
	}
	return fmt.Sprintf("cpu_offer_apu_upload(cpu, 0x%06xu, 0x%04xu); ", taken.PC&0xffffff, p.Read.Seg.Offset)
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
