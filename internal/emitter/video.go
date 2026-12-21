package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// The CFG check for a taken edge back to this exact PC and width is in
// EmitFunction. Inspect the final typed body, including fused load/test pairs.
func beamPoll(code []instructionIR, c *codegen.CompactCatalog, pc uint32) bool {
	var ops [ir.LogicLimit + 2][]ir.Op
	if len(code) > len(ops) {
		return false
	}
	for i, instruction := range code {
		if dispatchBoundary(instruction) {
			return false
		}
		ops[i] = instruction.ops
	}
	if ir.BeamPoll(ops[:len(code)]) {
		return true
	}
	if c.Semantic.PredicateIR {
		if _, ok := ir.NormalizeBeam(ops[:len(code)]); ok {
			c.NoteSemantic("PREDICATE_IR", pc)
			return true
		}
	}
	return false
}

// Locate transfers before choosing native macros or packed runs. Spans
// starting earlier in the block must stop before the first matched load.
func nextPPUWrites(code []instructionIR, start int) (int, ir.PPUWriteRun) {
	for i := start; i+8 <= len(code); i++ {
		if len(code[i].ops) == 0 {
			continue
		}
		if _, ok := code[i].ops[0].(ir.Read); !ok {
			continue
		}
		var ops [64][]ir.Op
		n := 0
		for _, ins := range code[i:min(i+len(ops), len(code))] {
			if dispatchBoundary(ins) {
				break
			}
			ops[n] = ins.ops
			n++
		}
		if p, ok := ir.PlanPPUWrites(ops[:n]); ok {
			return i, p
		}
	}
	return len(code), ir.PPUWriteRun{}
}

func compactPPUWrites(ctx *codegen.Context, p ir.PPUWriteRun, code []instructionIR, pack bool) []string {
	helper := ctx.Compact.PPUWriteHelper(p)
	lines := guardedWrites(ctx, helper, code, pack)
	if lines != nil {
		noteGuard(ctx, code, pack, "PPU_WRITES", helper, code[0].decoded.Instruction.Address)
	}
	return lines
}
