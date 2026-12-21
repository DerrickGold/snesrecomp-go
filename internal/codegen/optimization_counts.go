package codegen

import "maps"

// IROperations records the size of one routine's instruction IR on both
// sides of semantic optimization, before packed/native lowering.
type IROperations struct {
	Before, After int
}

// SemanticCounts snapshots compiler events, including rejected candidates.
// Each event counts a guest PC just once across all decoded width variants.
func (c *CompactCatalog) SemanticCounts() map[string]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	counts := make(map[string]int, len(c.semanticSites))
	for kind, sites := range c.semanticSites {
		counts[kind] = len(sites)
	}
	return counts
}

// PassCounts omits events that only describe discovery or rejection. A pass
// with several lowering paths still counts a shared guest address once.
func (c *CompactCatalog) PassCounts() map[string]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]int)
	maps.Copy(out, c.emissionCounts)
	count := func(pass string, kinds ...string) {
		if len(kinds) == 1 {
			out[pass] = len(c.semanticSites[kinds[0]])
			return
		}
		seen := map[uint32]struct{}{}
		for _, kind := range kinds {
			maps.Copy(seen, c.semanticSites[kind])
		}
		out[pass] = len(seen)
	}
	count("semantic-rounds", "SEMANTIC_ROUND")
	out["semantic-compact"] += len(c.semanticSites["COMPACT_TEMPLATE"])
	count("predicate-ir", "PREDICATE_IR")
	count("search-logic", "SEARCH_LOGIC")
	count("region-countdown", "REGION_COUNTDOWN")
	count("region-stack", "REGION_STACK")
	count("region-multi-exit", "REGION_MULTI_EXIT")
	count("graph-state", "GRAPH_STATE")
	count("region-profit", "REGION_CLONE_SKIPPED")
	count("region-lookups", "LOOKUP_CHAIN")
	count("interrupt-frames", "INTERRUPT_SAVES", "INTERRUPT_RESTORES")
	count("interrupt-dispatch", "IRQ_VECTOR")
	count("interrupt-phases", "IRQ_PHASE", "IRQ_POINTER")
	count("interrupt-calls", "IRQ_JSR", "IRQ_JSL")
	count("interrupt-dma", "IRQ_DMA")
	count("interrupt-registers", "IRQ_REGISTERS")
	count("shared-proofs", "SHARED_WRITE_GUARD", "SHARED_SOURCE_BOUNDS")
	count("ipl-streams", "IPL_STREAMS")
	count("word-streams", "WORD_STREAMS")
	count("beam-polls", "BEAM_POLLS")
	count("ppu-writes", "PPU_WRITES")
	count("gathers", "GATHERS")
	count("live", "STATE_NATIVE", "STATE_PACKABLE")
	count("fusion", "LOAD_LOGIC", "LOGIC_CHAIN")
	count("library", "PAIRED")
	count("calls", "CALL")
	count("nested", "NESTED")
	count("loops", "LOOP_NATIVE", "LOOP_PACKABLE")
	count("chains", "CHAIN_NATIVE", "CHAIN_PACKED")
	count("callbacks", "CALLBACK_LOOP")
	return out
}

// Record only helpers whose entry survived the final caller scan. Count
// distinct guest roots, not plans or shared C bodies. A root can exercise
// several proofs, so different pass totals are not additive.
func (c *CompactCatalog) regionCounts(used map[string]bool) map[string]int {
	counts := map[string]int{"packed-runs": 0, "packed-narrow": 0, "packed-families": 0, "packed-flow": 0}
	// Count extra plans served by an existing body, including exact
	// duplicates. As with region-state, discard unreferenced helpers.
	shared := map[string]bool{}
	counts["share-region-bodies"] = 0
	counts["share-call-exits"] = 0
	if c.Semantic.ShareCallExits && c.DirectRoutes {
		for name := range c.callSites {
			if used == nil || used[name] {
				counts["share-call-exits"]++
			}
		}
	}
	sites := map[string]map[uint32]bool{}
	for _, pass := range []string{"region-state", "region-addresses", "region-exits", "region-traversal", "region-memory", "algorithm-loops", "algorithm-fill", "algorithm-dispatch"} {
		sites[pass] = map[uint32]bool{}
	}
	for _, plans := range c.RegionState {
		for _, p := range plans {
			if p.Helper == "" || used != nil && !used[p.Helper] {
				continue
			}
			if c.Semantic.ShareRegionBodies && p.Fill == nil && p.Dispatch == nil && p.Scatter == nil {
				if shared[p.Helper] {
					counts["share-region-bodies"]++
				}
				shared[p.Helper] = true
			}
			root := p.Root.Address
			sites["region-state"][root] = true
			if a := p.Addresses; a != nil && (a.Checks > a.Remaining || a.IndependentPB || a.NoRetry || a.Affine) {
				sites["region-addresses"][root] = true
			}
			if len(p.Exits) > 1 || p.Recovery != nil && len(p.Recovery.Restarts) != 0 {
				sites["region-exits"][root] = true
			}
			if p.Traversal != nil {
				sites["region-traversal"][root] = true
			}
			if p.Memory != nil {
				sites["region-memory"][root] = true
			}
			if p.Algorithm != nil || p.Scatter != nil {
				sites["algorithm-loops"][root] = true
			}
			if p.Fill != nil {
				sites["algorithm-fill"][root] = true
			}
			if p.Dispatch != nil {
				sites["algorithm-dispatch"][root] = true
			}
		}
	}
	for name, pcs := range sites {
		counts[name] = len(pcs)
	}
	return counts
}

// A short branch, short extended ID or compressed address is evidence of
// narrowing. Count a serialized operation once even if two encodings shrink.
func narrowedRecord(op CompactRunOp, id uint32, widths []int, escapeBytes int) bool {
	if id >= 255 && escapeBytes == 1 || op.relative && widths[0] == 1 {
		return true
	}
	if op.pair != nil {
		n := len(op.pair[0].args)
		return narrowedAddress(op.pair[0], widths[:n]) || narrowedAddress(op.pair[1], widths[n:])
	}
	return narrowedAddress(op, widths)
}

func narrowedAddress(op CompactRunOp, widths []int) bool {
	return op.addressMode != 0 && !hasFixedAddress(op, widths) && op.args[op.addressMode-1].value < 4096
}
