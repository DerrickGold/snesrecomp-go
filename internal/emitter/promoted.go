package emitter

import (
	"fmt"
	"slices"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
	"github.com/DerrickGold/snesrecomp-go/internal/promote"
)

// promotedBlocks cuts a routine for its promoted body. That one gets more
// blocks than control flow calls for, because it checks what it relies on at
// their starts. What the ordinary body treats as a whole stays whole: a wait,
// and the end of a routine that moves its return address to another stack.
func promotedBlocks(graph *decoder.Graph, natural *cfg.Graph, shuttles map[decoder.DecodeKey]*returnWordShuttle, software Software) *cfg.Graph {
	whole := map[decoder.DecodeKey]cfg.Split{}
	for key, b := range natural.Blocks {
		if taken := successor(b.Successors, 1); taken != nil && statePoll(natural, b, *taken) {
			for _, i := range natural.Blocks[*taken].Instructions {
				whole[i.Key] = cfg.Split{}
			}
			for _, i := range b.Instructions {
				whole[i.Key] = cfg.Split{}
			}
		}
		if shuttle := shuttles[key]; shuttle != nil {
			for n, i := range b.Instructions[shuttle.pull:] {
				whole[i.Key] = cfg.Split{Before: n == 0}
			}
		}
	}
	return cfg.BuildSplit(graph, func(i *decoder.DecodedInstruction) cfg.Split {
		if at, ok := whole[i.Key]; ok {
			return at
		}
		at := promotedSplit(i.Instruction)
		if software.Handles(i.Instruction) {
			at.Before, at.After = true, true
		}
		return at
	})
}

// Handles says the instruction is a call to the program's own handler.
func (s Software) Handles(i *cpu65816.Instruction) bool {
	return s.BRK && i.Mnemonic == "BRK" || s.COP && i.Mnemonic == "COP"
}

// inBreakRun tells a software interrupt from a row of zeros.
func inBreakRun(g *cfg.Graph, b *cfg.Block) bool {
	breaks := func(key decoder.DecodeKey, last bool) bool {
		at := g.Blocks[key]
		if at == nil {
			return false
		}
		i := at.Instructions[0].Instruction
		if last {
			i = at.Last().Instruction
		}
		return i.Mnemonic == "BRK"
	}
	if b.Last().Instruction.Mnemonic != "BRK" {
		return false
	}
	for _, key := range b.Successors {
		if breaks(key, false) {
			return true
		}
	}
	for _, key := range b.Predecessors {
		if breaks(key, true) {
			return true
		}
	}
	return false
}

// promotedSplit puts a block boundary behind every instruction that can change
// D, DB or the widths unpredictably, because a promoted body checks them there
// and the ordinary body needs a label to continue at. A resolved table jump
// starts a block, so its index is checked before anything in the block runs.
// The same holds for a sixteen-bit index register that just got a new value.
func promotedSplit(i *cpu65816.Instruction) (at cfg.Split) {
	switch i.Mnemonic {
	case "PLP", "PLB", "PLD", "TCD", "TCS", "TXS", "MVN", "MVP":
		at.After = true
	case "TAX", "TAY", "PLX", "PLY":
		at.After = i.X == 0
	case "LDX", "LDY":
		at.After = i.X == 0 && i.Mode != cpu65816.IMM
	}
	at.Before = resolvedTable(i) != nil
	return at
}

// resolvedTable describes a plain JSR or JMP whose table the decoder closed.
// The other dispatch forms rearrange the stack or the widths on the way.
func resolvedTable(i *cpu65816.Instruction) *promote.Table {
	if len(i.DispatchEntries) == 0 || i.DispatchOpen || i.DispatchTerminal || i.DispatchReturn != nil || i.DispatchSEP != 0 ||
		i.NativeReturnTable != nil || i.DispatchIndexReg != "X" && i.DispatchIndexReg != "Y" ||
		i.Mnemonic != "JSR" && i.Mnemonic != "JMP" || i.Mode == cpu65816.INDIR && len(i.DispatchTableBase) == 1 {
		return nil
	}
	t := &promote.Table{UseY: i.DispatchIndexReg == "Y", Divisor: 2, Tail: i.Mnemonic == "JMP"}
	if i.DispatchKind == "long" {
		t.Long = true
		t.Divisor = 3
	}
	if len(i.DispatchTableBase) >= 2 {
		t.Divisor = 1
	}
	for _, entry := range i.DispatchEntries {
		t.Entries = append(t.Entries, entry&0xffffff)
	}
	return t
}

// promotedHook says that a block has a place where the port steps in. The
// entry of a routine that the port only replaces at times is none: its
// predicate has declined before any body begins.
func promotedHook(b *cfg.Block, entry decoder.DecodeKey, options FunctionOptions) bool {
	if b.Entry == entry && options.HLEFunctionIf.Function != "" {
		pc := uint16(b.Instructions[0].Instruction.Address)
		if options.HLEDispatch[pc] != "" || options.Decode.HLEDispatch[pc] != "" {
			return true
		}
		rest := *b
		rest.Instructions = b.Instructions[1:]
		b = &rest
	}
	return containsHook(b, options)
}

// statusContext names the status bytes on the stack, as far as the decoder
// knows them.
func statusContext(key decoder.DecodeKey) uint64 { return uint64(key.PDepth)<<32 | uint64(key.PStack) }

// promotedUnit captures the guest program before any pass rewrites it. The
// analysis must not depend on which emission strategy the port selected.
func promotedUnit(name string, graph *decoder.Graph, natural *cfg.Graph, shuttles map[decoder.DecodeKey]*returnWordShuttle, options FunctionOptions) *promote.Unit {
	g := promotedBlocks(graph, natural, shuttles, options.Software)
	order := depthFirstOrder(g)
	index := make(map[decoder.DecodeKey]int, len(order))
	for i, key := range order {
		index[key] = i
	}
	words := map[decoder.DecodeKey]bool{}
	for key, shuttle := range shuttles {
		words[natural.Blocks[key].Instructions[shuttle.pull].Key] = true
	}
	u := &promote.Unit{
		Key:  ir.HandlerKey{Address: g.Entry.PC, M: g.Entry.M, X: g.Entry.X},
		Name: name, Entry: index[g.Entry], Hooked: options.HLEFunctionIf.Function != "",
	}
	switch {
	case options.HLEFunction != "" || options.HLESPCUpload:
		u.Opaque = "replaced"
	case options.HLEFunctionIf.Family != "" || options.HLEFunctionIf.StandaloneEntry:
		u.Opaque = "native_family"
	case options.RegionWrapper != nil:
		u.Opaque = "shared_region"
	case options.TailCallPC != nil:
		u.Opaque = "configured_tail"
	case options.EntrySOffset != 0:
		u.Opaque = "entry_stack_offset"
	case options.Threaded != nil:
		u.Opaque = "threaded"
	}
	next := 0
	fresh := func() ir.Value {
		next++
		return ir.Value{ID: next}
	}
	for _, key := range order {
		b := g.Blocks[key]
		p := promote.Block{PC: key.PC, M: key.M & 1, X: key.X & 1, Context: statusContext(key),
			Label: key.M&1<<1 | key.X&1, Origin: len(u.Blocks), Lead: b.Lead}
		last := b.Last().Instruction
		if words[key] {
			p.Barrier = "return_word"
		} else if promotedHook(b, g.Entry, options) {
			p.Barrier = "hook"
		} else if taken := successor(b.Successors, 1); taken != nil && statePoll(g, b, *taken) {
			if p.Poll = strings.TrimSpace(memoryPollWait(g, b, *taken)); p.Poll == "" {
				p.Barrier = "poll" // the sound ports have services of their own
			}
			switch read := g.Blocks[*taken].Instructions[0].Instruction; read.Mode {
			case cpu65816.ABS:
				p.PollsDevice = read.Operand&0xffff >= 0x2000
			case cpu65816.LONG:
				window, _ := ir.WorkRAMBank(byte(read.Operand >> 16))
				if _, ram := window.Address(read.Operand & 0xffff); !ram {
					p.Poll = ""
				}
			}
		} else if _, forced := forcedVariant(options, last.Address); forced {
			p.Barrier = "configured_call_width"
		}
		for _, raw := range b.Instructions {
			i := raw.Instruction
			switch {
			case i.Mnemonic == "COP" && options.Decode.CopDispatch != "":
				p.Barrier = "cop_dispatch"
			case options.Software.Handles(i) && !inBreakRun(g, b):
				p.Yields = true
			case i.Mnemonic == "BRK" || i.Mnemonic == "COP":
				p.Barrier = "break"
			}
			if len(i.DispatchEntries) > 0 || i.NativeReturnTable != nil || i.DispatchOpen || i.DispatchKind != "" {
				p.Table = resolvedTable(i)
				// Without listed targets, a call resolves its live pointer in
				// the registry like any other.
				live := i.NativeReturnTable == nil && i.Mnemonic == "JSR" && len(i.DispatchEntries) == 0
				if p.Table == nil && !live && (!i.DispatchOpen || i.Mnemonic != "JMP") {
					p.Barrier = "dispatch"
				}
				for _, target := range i.DispatchEntries {
					p.Dispatch = append(p.Dispatch, ir.HandlerKey{Address: target & 0xffffff, M: i.M & 1, X: i.X & 1})
				}
			}
			ops := lowering.Lower(i, fresh)
			if options.RdnmiReadSites {
				ir.AnnotateRdnmiReads(ops, i.Address)
			}
			for n, op := range ops {
				c, ok := op.(ir.Call)
				if !ok || c.Target == nil || options.Codegen == nil {
					continue
				}
				if options.Codegen.TrapsCall(*c.Target) {
					p.Barrier = "invalid_target"
				}
				if pinned, ok := forcedVariant(options, i.Address); ok {
					c.EntryM, c.EntryX = pinned[0], pinned[1]
					ops[n] = c
				}
			}
			needs, sets := widthUse(i)
			p.Code = append(p.Code, promote.Instr{PC: i.Address & 0xffffff, M: i.M & 1, X: i.X & 1, Needs: needs, Sets: sets,
				Context: statusContext(raw.Key), Ops: ops})
		}
		for _, to := range b.Successors {
			target, ok := index[to]
			if !ok {
				target = -1
			}
			p.Next = append(p.Next, promote.Edge{Target: target, PC: to.PC & 0xffffff, M: to.M & 1, X: to.X & 1, Label: to.M&1<<1 | to.X&1})
		}
		if p.Barrier == "" {
			p.Barrier = classifyTransfer(&p, last)
		}
		u.Blocks = append(u.Blocks, p)
	}
	return u
}

// widthUse says which of M and X an instruction depends on, for its length or
// for what it does, and which it replaces, both as M << 1 | X. A status push
// stores them but works the same at any.
func widthUse(i *cpu65816.Instruction) (needs, sets uint8) {
	const m, x = 2, 1
	switch i.Mnemonic {
	case "SEP", "REP":
		return 0, uint8(i.Operand >> 4 & 3)
	case "PLP":
		return 0, m | x
	case "LDA", "STA", "STZ", "ADC", "SBC", "AND", "ORA", "EOR", "CMP", "BIT", "TSB", "TRB",
		"ASL", "LSR", "ROL", "ROR", "INC", "DEC", "INA", "DEA", "PHA", "PLA":
		needs = m
	case "TXA", "TYA":
		needs = m | x
	case "LDX", "LDY", "STX", "STY", "CPX", "CPY", "INX", "INY", "DEX", "DEY", "PHX", "PHY", "PLX", "PLY",
		"TAX", "TAY", "TXY", "TYX", "TSX", "TXS", "MVN", "MVP":
		needs = x
	case "JSR", "JSL", "JMP", "JML", "RTS", "RTL", "BRA", "BRL", "BEQ", "BNE", "BCC", "BCS", "BMI", "BPL", "BVC", "BVS",
		"CLC", "SEC", "CLV", "CLI", "SEI", "NOP", "PHP", "PHB", "PLB", "PHD", "PLD", "PHK", "PEA", "PER", "TCD", "TDC",
		"TCS", "TSC", "XBA":
	default:
		return m | x, 0
	}
	switch i.Mode {
	case cpu65816.DPX, cpu65816.DPY, cpu65816.ABSX, cpu65816.ABSY, cpu65816.LONGX, cpu65816.INDIRX, cpu65816.INDIRY,
		cpu65816.INDIRLY, cpu65816.INDIRDPX, cpu65816.STKIY:
		needs |= x
	}
	return needs, 0
}

// classifyTransfer completes a block's outgoing transfer and rejects shapes
// the promoted emitter has no form for.
func classifyTransfer(b *promote.Block, last *cpu65816.Instruction) string {
	var final ir.Op = ir.Nop{}
	if ops := b.Code[len(b.Code)-1].Ops; len(ops) > 0 {
		final = ops[len(ops)-1]
	}
	if b.Table != nil {
		switch final.(type) {
		case ir.Call:
			if len(b.Next) == 0 {
				return "successors"
			}
			for _, to := range b.Next {
				if to.PC != b.Next[0].PC {
					// The graph also lists the handlers. The first successor
					// is where the call returns.
					b.Next = b.Next[:1]
					break
				}
			}
		case ir.IndirectGoto:
			b.Next = nil
		default:
			return "dispatch"
		}
		return ""
	}
	want := 1
	switch op := final.(type) {
	case ir.CondBranch:
		want = 2
	case ir.Return:
		want = 0
	case ir.Goto:
		if len(b.Next) == 0 && last.Mnemonic == "JMP" && last.Mode == cpu65816.LONG {
			// The decoder ends a unit at a jump into another bank.
			b.Next = append(b.Next, promote.Edge{Target: -1, PC: last.Operand & 0xffffff, M: last.M & 1, X: last.X & 1,
				Label: last.M&1<<1 | last.X&1, Long: true})
		}
	case ir.IndirectGoto:
		b.Indirect, b.Operand = last.Opcode, uint16(last.Operand)
		return ""
	case ir.Call:
		if op.Indirect && (op.Long || op.TableBase == nil) {
			return "indirect_call"
		}
		if len(b.Next) == 0 {
			return "successors"
		}
		for _, to := range b.Next {
			if to.PC != b.Next[0].PC {
				return "successors"
			}
		}
		return ""
	}
	if len(b.Next) != want {
		return fmt.Sprintf("successors:%T:%d", final, len(b.Next))
	}
	return ""
}

func forcedVariant(options FunctionOptions, pc uint32) ([2]uint8, bool) {
	if options.Codegen == nil {
		return [2]uint8{}, false
	}
	v, ok := options.Codegen.ForceVariantAt[pc&0xffffff]
	return v, ok
}

// emitPromoted writes the promoted body, and cuts the ordinary one wherever it
// can come back to that. Nothing else changes in there, so a routine without a
// promoted body, or one that never comes back, has its usual blocks.
func (r *FunctionResult) emitPromoted(options FunctionOptions, context *codegen.Context) (err error) {
	entry := r.Graph.Entry
	r.Promoted, err = options.Promoted.Emit(ir.HandlerKey{Address: entry.PC & 0xffffff, M: entry.M, X: entry.X}, promotedCalls{context, r.Graph})
	if err != nil || r.Promoted == nil {
		return err
	}
	r.promotedResumes = make([]decoder.DecodeKey, len(r.Promoted.Resumes))
	pins := make(map[decoder.DecodeKey]bool, len(r.Promoted.Resumes))
	for n, at := range r.Promoted.Resumes {
		i := slices.IndexFunc(r.Graph.Order, func(key decoder.DecodeKey) bool {
			return key.PC&0xffffff == at.PC&0xffffff && key.M&1<<1|key.X&1 == at.Label && statusContext(key) == at.Context
		})
		if i < 0 {
			return fmt.Errorf("promoted body resumes at $%06X, where the ordinary one has no instruction", at.PC)
		}
		r.promotedResumes[n], pins[r.Graph.Order[i]] = r.Graph.Order[i], true
	}
	r.CFG = cfg.BuildSplit(r.Graph, func(i *decoder.DecodedInstruction) cfg.Split { return cfg.Split{Before: pins[i.Key]} })
	return nil
}

// promotedCalls names the ordinary transfers a promoted body falls back on.
type promotedCalls struct {
	context *codegen.Context
	graph   *decoder.Graph
}

func (c promotedCalls) Direct(op *ir.Call) (string, bool) {
	return c.context.PromotedCall(op), c.context.Promoted.DirectRoutes
}

func (c promotedCalls) Table(pc uint32, entry string) string {
	for _, key := range c.graph.Order {
		if i := c.graph.Instructions[key].Instruction; i.Address&0xffffff == pc {
			if table := promotedDispatchTable(c.context, i); table != "" {
				if entry != "" {
					return fmt.Sprintf("sr_compact_dispatch_tail(cpu, &%s, %s)", table, entry)
				}
				return fmt.Sprintf("sr_compact_dispatch_indexed(cpu, &%s)", table)
			}
		}
	}
	return ""
}

// pinPromoted keeps the block passes away from where a promoted body comes
// back. They would take the labels with them.
func (r *FunctionResult) pinPromoted(order []decoder.DecodeKey, blocked []bool) []bool {
	if len(r.promotedResumes) == 0 {
		return blocked
	}
	if blocked == nil {
		blocked = make([]bool, len(order))
	}
	for i, key := range order {
		blocked[i] = blocked[i] || slices.Contains(r.promotedResumes, key)
	}
	return blocked
}

// promotedSelector starts the selectors a shared region reserves for blocks
// where its owner's promoted body can hand back.
const promotedSelector = 0x8000

// enterPromoted runs the promoted body in front of the ordinary one, behind
// the routine's complete entry contract. The ordinary body follows inline, or
// in the named region helper, which takes a selector for each resume block.
func (r *FunctionResult) enterPromoted(emitted []decoder.DecodeKey, helper string) ([]string, error) {
	lines := []string{
		fmt.Sprintf("  { const int _promoted = sr_promoted_run(cpu, (uint32)_entry_s | (uint32)_hrv << 16, &%s);", r.Promoted.Descriptor),
		"    if (_promoted < 0) return (RecompReturn)(-1 - _promoted);",
	}
	if len(r.Promoted.Resumes) > 0 {
		lines = append(lines, "    switch (_promoted) {", "    case 0: break;")
		for n, at := range r.Promoted.Resumes {
			key := r.promotedResumes[n]
			if !slices.Contains(emitted, key) {
				return nil, fmt.Errorf("promoted body resumes at a removed block $%06X", key.PC)
			}
			to := "goto " + label(key) + ";"
			if helper != "" {
				to = fmt.Sprintf("return %s(cpu, _entry_s, _hrv, (uint16)0x%xu);", helper, promotedSelector+n+1)
			}
			lines = append(lines, fmt.Sprintf("    case 0x%05x: %s", at.Code, to))
		}
		lines = append(lines, "    default: return sr_promoted_missing(cpu, (uint32)_promoted);", "    }")
	}
	return append(lines, "  }"), nil
}
