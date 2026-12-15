package emitter

import (
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

func TestRegionProfitReleasesOnlyUnusedPins(t *testing.T) {
	c := codegen.NewCompactCatalog()
	key := func(i uint32) ir.HandlerKey { return ir.HandlerKey{Address: 0x8000 + i} }
	rejected := &regions.StatePlan{Kind: "branch", Root: key(0),
		Blocks: make([]regions.StateNode, 2), Exits: []regions.StateExit{{Key: key(1)}, {Key: key(2)}}}
	// The loop shares an exit with the branch. A third plan has no reachable exit.
	kept := &regions.StatePlan{Kind: "loop", Root: key(3), End: key(2)}
	missing := &regions.StatePlan{Kind: "linear", Root: key(1), End: key(4)}
	c.RegionState = map[ir.HandlerKey][]*regions.StatePlan{key(0): {rejected, kept, missing}}
	order := []decoder.DecodeKey{{PC: 0x8000}, {PC: 0x8001}, {PC: 0x8002}, {PC: 0x8003}}
	check := func(want []bool, skips int) {
		t.Helper()
		blocked := make([]bool, len(order))
		pinState(statePlacements(c, key(0), order), blocked)
		if !slices.Equal(blocked, want) || c.PassCounts()["region-profit"] != skips {
			t.Fatalf("pins %v, counts %v", blocked, c.PassCounts())
		}
	}
	check([]bool{true, true, true, true}, 0)
	c.Semantic.RegionProfit = true
	// Packed and native selection can now consume both unneeded labels.
	check([]bool{false, false, true, true}, 1)
	check([]bool{false, false, true, true}, 1)
}
