package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/config"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// VectorEntries lists the bank-zero addresses in the cartridge's interrupt
// vectors. The value marks the one the machine starts at.
func VectorEntries(image rom.Image) map[uint32]bool {
	entries := make(map[uint32]bool)
	for _, seed := range config.AppendAutoVectorEntries(image, nil) {
		entries[uint32(seed.Start)] = entries[uint32(seed.Start)] || seed.Name == "I_RESET"
	}
	return entries
}

// Software says which of BRK and COP a program uses as calls. Most leave both
// vectors at a bare RTI or at nothing, and then a BRK is data read as code.
type Software struct{ BRK, COP bool }

// SoftwareInterrupts looks for a handler that does something and returns.
func SoftwareInterrupts(image rom.Image) Software {
	handled := func(vector uint16) bool {
		at, err := image.Offset(0, vector)
		if err != nil || at+1 >= len(image) {
			return false
		}
		pc := uint16(image[at]) | uint16(image[at+1])<<8
		m, x := uint8(0), uint8(0)
		for n := 0; n < 64 && pc >= 0x8000; n++ {
			offset, err := image.Offset(0, pc)
			if err != nil || offset >= len(image) {
				return false
			}
			i, err := cpu65816.DecodeMapped(image, nil, offset, pc, 0, m, x)
			if err != nil || i == nil {
				return false
			}
			switch i.Mnemonic {
			case "RTI":
				return n > 0
			case "SEP":
				m, x = m|uint8(i.Operand>>5&1), x|uint8(i.Operand>>4&1)
			case "REP":
				m, x = m&^uint8(i.Operand>>5&1), x&^uint8(i.Operand>>4&1)
			case "JMP", "BRA", "BRL":
				if i.Mode != cpu65816.ABS && i.Mode != cpu65816.REL && i.Mode != cpu65816.REL16 {
					return false
				}
				pc = uint16(i.Operand)
				continue
			case "BRK", "COP", "STP", "WDM", "RTS", "RTL", "JML":
				return false
			}
			pc += uint16(i.Length)
		}
		return false
	}
	return Software{BRK: handled(0xffe6), COP: handled(0xffe4)}
}

// InterruptRoots supplies hints, never new decode roots. A bounded look
// through a fixed-width vector is enough to find a direct bank transfer.
// The final routine still has to pass the typed frame checks on its own.
func InterruptRoots(image rom.Image) map[uint32]ir.InterruptRoot {
	roots := make(map[uint32]ir.InterruptRoot)
	for _, seed := range config.AppendAutoVectorEntries(image, nil) {
		if seed.Name == "I_RESET" || seed.EntryMX.M != 0 || seed.EntryMX.X != 0 {
			continue
		}
		pc := uint32(seed.Start)
		roots[pc] = ir.HardwareVector
		g, err := decoder.DecodeFunction(image, 0, seed.Start, 0, 0, decoder.Options{MaxInstructions: 3})
		if err != nil || len(g.Order) == 0 || len(g.Order) > 2 {
			continue
		}
		flow := cfg.Build(g)
		order := depthFirstOrder(flow)
		typed := make(map[decoder.DecodeKey][]instructionIR)
		n := 0
		for _, k := range order {
			for _, ins := range flow.Blocks[k].Instructions {
				ops := lowering.Lower(ins.Instruction, func() ir.Value { n++; return ir.Value{ID: n} })
				typed[k] = append(typed[k], instructionIR{ins, ops})
			}
		}
		if target, ok := lowerFlow(order, flow, typed, nil).InterruptCall(); ok {
			if roots[target] == ir.NoInterrupt {
				roots[target] = ir.CalledHandler
			}
		} else if len(g.Order) == 1 {
			ins := g.Instructions[g.Entry].Instruction
			if ins.Mnemonic == "JMP" && ins.Mode == cpu65816.LONG && roots[ins.Operand] == ir.NoInterrupt {
				roots[ins.Operand] = ir.JumpedHandler
			}
		}
	}
	return roots
}

// Reserve only the verified register spans, leaving the body available
// to all other planners. A live dispatch never becomes a guessed edge.
func interruptRuns(ctx *codegen.Context, flow ir.RoutineFlow, order []decoder.DecodeKey, lowered map[decoder.DecodeKey][]instructionIR, options FunctionOptions) map[decoder.DecodeKey][]ir.InterruptRun {
	pc := flow.Blocks[flow.Entry].PC
	root := ctx.Compact.InterruptRoots[pc]
	plan := flow.PlanInterrupt(root)
	if plan.Wrapper {
		ctx.Compact.NoteSemantic("INTERRUPT_WRAPPERS", pc)
	}
	var runs map[decoder.DecodeKey][]ir.InterruptRun
	add := func(i int, r ir.InterruptRun) bool {
		k := order[i]
		code := lowered[k]
		n := len(r.Stack)
		if r.RTI {
			n++
		}
		for _, ins := range code[r.Start : r.Start+n] {
			p := uint16(ins.decoded.Instruction.Address)
			_, hook := options.Decode.HLEEntryPCs[p]
			if dispatchBoundary(ins) || hook || options.HLEDispatch[p] != "" || options.Decode.HLEDispatch[p] != "" {
				return false
			}
		}
		if runs == nil {
			runs = make(map[decoder.DecodeKey][]ir.InterruptRun)
		}
		runs[k] = append(runs[k], r)
		return true
	}
	if len(plan.Saves.Stack) > 0 && !add(flow.Entry, plan.Saves) {
		plan.Paired = false
	}
	for i, r := range plan.Restores {
		if !add(i, r) {
			plan.Paired = false
		}
	}
	if plan.Paired {
		ctx.Compact.NoteSemantic("INTERRUPT_PAIRED", pc)
	}
	return runs
}

// Every successful restore ending at RTI has already read the live status
// byte. The unmodified RTI follows on a guard miss. RTL retains the full
// existing return-owner machinery, including non-local exits.
func compactInterrupt(ctx *codegen.Context, run ir.InterruptRun, code []instructionIR, pack bool) []string {
	name := ctx.Compact.InterruptHelper(run)
	guard := "if (!" + name + "(cpu)) {"
	// Emit the return as its own line so the normal activation cleanup
	// sees it just like the scalar RTI.
	lines := []string{guard}
	if run.RTI {
		lines = []string{"if (" + name + "(cpu)) {", "  return RECOMP_RETURN_NORMAL;", "} else {"}
	}
	var result []string
	if pack {
		if call, n := compactRun(ctx.Compact, code, nil); n == len(code) {
			result = append(lines, "  "+call, "}")
		}
	}
	if result == nil {
		result = compactGuardFallback(ctx, lines, code)
	}
	if result != nil {
		kind := "INTERRUPT_SAVES"
		if run.Restore {
			kind = "INTERRUPT_RESTORES"
		}
		ctx.Compact.NoteSemantic(kind, code[0].decoded.Instruction.Address)
		noteGuard(ctx, code, pack, kind, name, code[0].decoded.Instruction.Address)
	}
	return result
}
