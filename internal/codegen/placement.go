package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// PackedPlacement contains target limits and optional static graph membership.
// None of these inputs authorize removing a guard, instruction or entry.
type PackedPlacement struct {
	NativeUnits, HandlerSwaps int
	Preferred                 map[uint32]bool
}

func (c *CompactCatalog) runPriority(r compactRun, ids map[string]uint32) ir.RunPriority {
	var p ir.RunPriority
	if r.pc != nil {
		p.Preferred = c.Placement.Preferred[*r.pc]
	}
	if c.PackedFastCount > 0 {
		for _, op := range r.ops {
			if ids[op.key] >= uint32(c.PackedFastCount+2) {
				p.Secondary++
			}
		}
	}
	return p
}

// Allocate only after the final whole-run selection. A family or a pair has
// a different encoding from its input IR, so count the actual packed ops.
// No escaped ID may move across the one-byte boundary. Re-encode the pool
// and relocate its branches once with the final IDs.
func (c *CompactCatalog) allocateHandlers(h *strings.Builder, names, keys []string, runs map[string]compactRun, ids map[string]uint32, refs map[string]int, plans []ir.WholeRun) {
	removed := make([]bool, len(names))
	for _, p := range plans {
		for _, i := range p.Runs {
			removed[i] = true
		}
	}
	demand := make([]ir.HandlerDemand, min(253, len(keys)))
	uses := make([]int, len(demand))
	for i, name := range names {
		if removed[i] {
			continue
		}
		r := runs[name]
		weight := 1 + min(4, refs[name])
		if r.pc != nil {
			if c.Placement.Preferred[*r.pc] {
				weight *= 4
			}
			if c.wholeLoops[*r.pc] {
				weight *= 2
			}
		}
		for _, o := range r.ops {
			k := int(ids[o.key]) - 2
			if k < 0 || k >= len(demand) {
				continue
			}
			demand[k].Weight += weight
			uses[k] += refs[name]
			// The key fixes the emitted template. Take the largest estimate
			// across equivalent encodings, independent of interning order.
			units := ir.HandlerUnits(o.typed, len(o.args))
			if o.relative || o.pair != nil || o.addressMode != 0 {
				units = 0
			}
			demand[k].Units = max(demand[k].Units, units)
		}
	}
	moves := ir.PlaceHandlers(demand, c.PackedFastCount, c.Placement.HandlerSwaps)
	delta, raw := 0, 0
	for _, m := range moves {
		a, b := m.Primary, m.Secondary
		delta += demand[b].Weight - demand[a].Weight
		raw += uses[b] - uses[a]
		keys[a], keys[b] = keys[b], keys[a]
		ids[keys[a]], ids[keys[b]] = uint32(a+2), uint32(b+2)
	}
	fmt.Fprintf(h, "#define SNESRECOMP_PLACEMENT_SWAPS %d\n#define SNESRECOMP_PLACEMENT_WEIGHT_GAIN %d\n#define SNESRECOMP_PLACEMENT_REFERENCE_GAIN %d\n", len(moves), delta, raw)
}
