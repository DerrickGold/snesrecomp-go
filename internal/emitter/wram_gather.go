package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Select the same straight-line IR prefix before choosing native or
// packed emission. Keep the ordinary bus operations behind one guard.
// The plan cannot cross an alternate entry or a control-flow instruction.
func compactGather(ctx *codegen.Context, code []instructionIR, beforeIO int, o FunctionOptions, pack bool) ([]string, int) {
	if len(code) < 4 || code[0].decoded.Key.X != 1 {
		return nil, 0
	}
	var block [32][]ir.Op
	n := 0
	for _, item := range code[:min(len(code), len(block))] {
		if dispatchBoundary(item) {
			break
		}
		block[n] = item.ops
		n++
	}
	p, ok := ir.PlanWRAMGather(block[:min(n, beforeIO)])
	// A full-bank gather can interpret the same absolute addresses as
	// WRAM that a low-bank program interprets as I/O. Only try extending
	// when the shorter prefix did not already qualify on its own.
	if !ok && beforeIO < n {
		p, ok = ir.PlanWRAMGather(block[:n])
		ok = ok && p.FullBank
	}
	if !ok {
		return nil, 0
	}
	helper := ctx.Compact.WRAMGatherHelper(p, block[:p.Count])
	if helper == "" {
		return nil, 0
	}
	lines := []string{"if (!" + helper + "(cpu)) {"}
	start := 0
	for beforeIO < p.Count {
		i, program := nextRegisterProgram(code, beforeIO, ctx.Compact.Semantic, o)
		if i >= p.Count {
			break
		}
		end := i + program.Count
		// Never split an I/O group to extend a gather.
		if end > p.Count {
			return nil, 0
		}
		lines = compactOriginalOps(ctx, lines, code[start:i])
		if lines == nil {
			return nil, 0
		}
		burst := compactRegisterProgram(ctx, program, code[i:end], pack)
		if burst == nil {
			return nil, 0
		}
		for _, line := range burst {
			lines = append(lines, "  "+line)
		}
		start, beforeIO = end, end
	}
	fallback := compactGuardFallback(ctx, lines, code[start:p.Count])
	if fallback == nil {
		return nil, 0
	}
	noteGuard(ctx, code[:p.Count], pack, "GATHERS", helper, code[0].decoded.Instruction.Address)
	ctx.Compact.NoteSemantic("GATHERS", code[0].decoded.Instruction.Address)
	return fallback, p.Count
}

// Emit the original bus operations on a guard miss, in guest order.
func compactGuardFallback(ctx *codegen.Context, lines []string, code []instructionIR) []string {
	lines = compactOriginalOps(ctx, lines, code)
	if lines == nil {
		return nil
	}
	return append(lines, "}")
}

func compactOriginalOps(ctx *codegen.Context, lines []string, code []instructionIR) []string {
	for _, item := range code {
		ctx.CurrentSite = item.decoded.Instruction.Address & 0xffffff
		if call, ok := ctx.CompactInstruction(item.ops); ok {
			lines = append(lines, "  "+call)
			continue
		}
		for _, op := range item.ops {
			emitted, err := codegen.EmitOperation(ctx, op)
			if err != nil {
				return nil
			}
			for _, line := range emitted {
				lines = append(lines, "  "+line)
			}
		}
	}
	return lines
}
