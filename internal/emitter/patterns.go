package emitter

import (
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
)

func applyBlockPasses(c *codegen.CompactCatalog, order []decoder.DecodeKey, lowered map[decoder.DecodeKey][]instructionIR, shuttles map[decoder.DecodeKey]*returnWordShuttle) {
	for _, key := range order {
		if shuttles[key] == nil {
			lowered[key] = optimizeSemanticBlock(c, lowered[key])
		}
	}
}

// Only discovery needs an immutable input for re-evaluating the static
// template budget. Operations are immutable here. The passes replace
// instruction records and compact their slices in place.
type patternInput struct {
	order    []decoder.DecodeKey
	blocks   [][]instructionIR
	shuttles map[decoder.DecodeKey]*returnWordShuttle
	blocked  []bool
	graph    bool
}

func capturePatterns(order []decoder.DecodeKey, lowered map[decoder.DecodeKey][]instructionIR, shuttles map[decoder.DecodeKey]*returnWordShuttle, graph bool) *patternInput {
	p := &patternInput{order: slices.Clone(order), blocks: make([][]instructionIR, len(order)), shuttles: shuttles, graph: graph}
	for i, key := range order {
		p.blocks[i] = slices.Clone(lowered[key])
	}
	return p
}

// RecountPatterns visits the same typed IR as both backends without
// decoding, generating C, or counting speculative changes in the report.
func (r *FunctionResult) RecountPatterns(c *codegen.CompactCatalog) {
	p := r.patterns
	if p == nil {
		return
	}
	lowered := make(map[decoder.DecodeKey][]instructionIR, len(p.order))
	for i, key := range p.order {
		lowered[key] = slices.Clone(p.blocks[i])
	}
	applyBlockPasses(c, p.order, lowered, p.shuttles)
	if p.blocked != nil {
		f := lowerFlow(p.order, r.CFG, lowered, p.shuttles)
		applyState(c, f, p.order, lowered, p.blocked, p.graph)
	}
}
