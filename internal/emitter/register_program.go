package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Match before native and packed lowering. A branch, hook, unresolved
// dispatch or separate entry may not be swallowed by a program.
func nextRegisterProgram(code []instructionIR, start int, passes codegen.SemanticOptions, o FunctionOptions) (int, ir.RegisterProgram) {
	for i := start; i+1 < len(code); i++ {
		if len(code[i].ops) < 2 {
			continue
		}
		// Keep the cheap start check on the same proof as the planner.
		// Eligibility still stops at the first boundary below.
		if _, ok := ir.StoredValueFacts([][]ir.Op{code[i].ops, code[i+1].ops}); !ok {
			continue
		}
		var ops [48][]ir.Op
		n := 0
		for _, ins := range code[i:min(i+len(ops), len(code))] {
			if spanBoundary([]instructionIR{ins}, o) {
				break
			}
			ops[n] = ins.ops
			n++
		}
		if p := ir.PlanRegisterProgram(ops[:n], passes.InterruptDMA, passes.InterruptRegisters); p.Count > 0 {
			return i, p
		}
	}
	return len(code), ir.RegisterProgram{}
}

func compactRegisterProgram(ctx *codegen.Context, p ir.RegisterProgram, code []instructionIR, pack bool) []string {
	if ctx.Compact.Semantic.SharedProofs {
		if lines, _ := compactProvenWrites(ctx, code, ir.WriteSpan{Program: p}, false, pack, FunctionOptions{}); lines != nil {
			return lines
		}
	}
	helper := ctx.Compact.RegisterProgramHelper(p)
	lines := guardedWrites(ctx, helper, code, pack)
	if lines != nil {
		kind := "IRQ_REGISTERS"
		if p.HasDMA {
			kind = "IRQ_DMA"
		}
		ctx.Compact.NoteSemantic(kind, code[0].decoded.Instruction.Address)
		noteGuard(ctx, code, pack, kind, helper, code[0].decoded.Instruction.Address)
	}
	return lines
}

func guardedWrites(ctx *codegen.Context, helper string, code []instructionIR, pack bool) []string {
	guard := []string{"if (!" + helper + "(cpu)) {"}
	var lines []string
	if pack {
		if call, n := compactRun(ctx.Compact, code, nil); n == len(code) {
			lines = append(guard, "  "+call, "}")
		}
	}
	if lines == nil {
		lines = compactGuardFallback(ctx, guard, code)
	}
	return lines
}
