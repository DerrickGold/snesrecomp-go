package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Select straight-line runs with enough bus or ALU work to amortize a native
// helper call. This covers common loads/stores and arithmetic/store sequences.
func compactMacro(context *codegen.Context, instructions []instructionIR) (string, int) {
	const length = 3
	if len(instructions) < length {
		return "", 0
	}
	var operations []ir.Op
	weight := 0
	for _, instruction := range instructions[:length] {
		if len(instruction.decoded.Instruction.DispatchEntries) != 0 {
			return "", 0
		}
		weight += ir.MacroWeight(instruction.ops)
		operations = append(operations, instruction.ops...)
	}
	if weight < 6 {
		return "", 0
	}
	if call, ok := context.CompactMacro(operations); ok {
		return call, length
	}
	return "", 0
}

// Register fusion shares small, recurring sequences using the native macro
// catalog for the legacy native-only tuning option. Early IR tuning also
// can fuse packed instructions before the backend makes that choice.
func compactRegisterRun(context *codegen.Context, instructions []instructionIR) (string, int) {
	var ops [ir.MaxRegisterFusion][]ir.Op
	n := 0
	for n < min(len(instructions), len(ops)) {
		instruction := instructions[n]
		if dispatchBoundary(instruction) {
			break
		}
		ops[n] = instruction.ops
		n++
	}
	for ; n >= 2; n-- {
		fused, ok := ir.FuseRegisterRun(ops[:n])
		if !ok {
			continue
		}
		if call, selected := context.CompactMacro([]ir.Op{fused}); selected {
			return call, n
		}
	}
	return "", 0
}

// Fuse complete register-only instructions before native/packed selection.
// Keep each sequence inside its decoded block and away from dispatch sites.
func fuseRegisterInstructions(instructions []instructionIR) []instructionIR {
	result := make([]instructionIR, 0, len(instructions))
	for i := 0; i < len(instructions); {
		var ops [ir.MaxRegisterFusion][]ir.Op
		n := 0
		for n < min(len(instructions)-i, len(ops)) {
			instruction := instructions[i+n]
			if dispatchBoundary(instruction) {
				break
			}
			ops[n] = instruction.ops
			n++
		}
		instruction := instructions[i]
		consumed := 1
		for ; n >= 2; n-- {
			if fused, ok := ir.FuseRegisterRun(ops[:n]); ok {
				instruction.ops = []ir.Op{fused}
				consumed = n
				break
			}
		}
		result = append(result, instruction)
		i += consumed
	}
	return result
}

func dispatchBoundary(ins instructionIR) bool {
	d := ins.decoded.Instruction
	return len(d.DispatchEntries) != 0 || d.DispatchOpen || d.DispatchKind != "" || d.NativeReturnTable != nil
}

// Preserve the first decoder record of every combined instruction. A dispatch
// can have additional entries or observers, so it belongs to neither span.
func tuneCompactBlock(code []instructionIR, proveCalls bool) []instructionIR {
	result := make([]instructionIR, 0, len(code))
	for len(code) > 0 {
		if dispatchBoundary(code[0]) {
			result = append(result, code[0])
			code = code[1:]
			continue
		}
		n := 1
		for n < len(code) && !dispatchBoundary(code[n]) {
			n++
		}
		ops := make([][]ir.Op, n)
		for i := range ops {
			ops[i] = code[i].ops
		}
		var widths blockCallWidths
		for _, step := range ir.TuneBlock(ops) {
			if proveCalls {
				widths.markCalls(step.Ops)
				widths.stepTuned(step.Ops)
			}
			result = append(result, instructionIR{decoded: code[step.First].decoded, ops: step.Ops})
		}
		code = code[n:]
	}
	return result
}

// Existing reserved regions, packed runs and native macros get first
// choice. A template cannot consume a second entry, hook or dispatch.
func semanticMacro(c *codegen.Context, span []instructionIR, opt FunctionOptions) (string, int) {
	var code [ir.CompactWindow][]ir.Op
	n := 0
	for _, ins := range span[:min(len(span), len(code))] {
		if dispatchBoundary(ins) {
			break
		}
		pc := uint16(ins.decoded.Instruction.Address)
		if _, hook := opt.Decode.HLEEntryPCs[pc]; hook || opt.HLEDispatch[pc] != "" || opt.Decode.HLEDispatch[pc] != "" {
			break
		}
		code[n] = ins.ops
		n++
	}
	for ; n >= 2; n-- {
		if t, weight, ok := ir.CompactSequence(code[:n]); ok {
			if call, accepted := c.SemanticMacro(t, n, weight); accepted {
				return call, n
			}
		}
	}
	return "", 0
}
