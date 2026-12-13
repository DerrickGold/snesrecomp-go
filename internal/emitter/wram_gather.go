package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Select the same straight-line IR prefix before choosing native or
// packed emission. Keep the ordinary bus operations behind one guard.
// The plan cannot cross an alternate entry or a control-flow instruction.
func compactGather(ctx *codegen.Context, code []instructionIR) ([]string, int) {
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
	p, ok := ir.PlanWRAMGather(block[:n])
	if !ok {
		return nil, 0
	}
	helper := ctx.Compact.WRAMGatherHelper(p, block[:p.Count])
	if helper == "" {
		return nil, 0
	}
	ctx.Compact.NoteSemantic("GATHERS", code[0].decoded.Instruction.Address)
	lines := []string{"if (!" + helper + "(cpu)) {"}
	for _, item := range code[:p.Count] {
		ctx.CurrentSite = item.decoded.Instruction.Address & 0xffffff
		if call, ok := ctx.CompactInstruction(item.ops); ok {
			lines = append(lines, "  "+call)
			continue
		}
		for _, op := range item.ops {
			emitted, err := codegen.EmitOperation(ctx, op)
			if err != nil {
				return nil, 0
			}
			for _, line := range emitted {
				lines = append(lines, "  "+line)
			}
		}
	}
	return append(lines, "}"), p.Count
}
