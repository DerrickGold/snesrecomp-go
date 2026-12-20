package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regionfx"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
)

// InspectEffects rebuilds only one routine's original typed operations at
// a time, on request. Shared/packed bodies and elided flag writes must not
// hide guest effects. Retaining every unoptimized IR during generation would
// add substantial memory even to builds that never request a report.
func (r *FunctionResult) InspectEffects(k regionfx.Key, options FunctionOptions) regionfx.Routine {
	if r == nil || r.CFG == nil || r.DecodeBudgetStub || r.GarbageBRK != nil || options.HLEFunction != "" {
		return regionfx.Inspect(k, ir.RoutineFlow{}, nil, nil)
	}
	g := r.CFG
	if r.Promoted != nil && r.Graph != nil {
		g = cfg.Build(r.Graph)
	}
	order := depthFirstOrder(g)
	lowered := make(map[decoder.DecodeKey][]instructionIR, len(order))
	shuttles := make(map[decoder.DecodeKey]*returnWordShuttle)
	raw := make([][]*cpu65816.Instruction, len(order))
	hooks := make([]bool, len(order))
	next := 0
	value := func() ir.Value { next++; return ir.Value{ID: next} }
	for i, key := range order {
		b := g.Blocks[key]
		hooks[i] = containsHook(b, options) || options.HLEFunctionIf.Function != "" || options.TailCallPC != nil || options.HLESPCUpload || options.EntrySOffset != 0
		if shuttle := findReturnWordShuttle(b, options); shuttle != nil {
			shuttles[key] = shuttle
		}
		// Reuse the shared block-local D and DB proofs independently of
		// whether the eventual backend chooses direct WRAM accesses.
		var state ir.CompactState
		for _, d := range b.Instructions {
			ins := d.Instruction
			if options.Codegen != nil {
				if _, found := options.Codegen.ForceVariantAt[ins.Address]; found {
					hooks[i] = true
				}
			}
			ops := lowering.Lower(ins, value)
			state.Specialize(ops)
			lowered[key] = append(lowered[key], instructionIR{d, ops})
			raw[i] = append(raw[i], ins)
		}
	}
	return regionfx.Inspect(k, lowerFlow(order, g, lowered, shuttles), raw, hooks)
}
