package codegen

import (
	"fmt"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

func TestRegionCountsRequireEmittedHelpers(t *testing.T) {
	c := NewCompactCatalog()
	key := ir.HandlerKey{Address: 0x808000}
	p := &regions.StatePlan{Root: key, Helper: "kept", Algorithm: &regions.AlgorithmPlan{}, Traversal: &regions.TraversalPlan{}}
	wider := *p
	wider.Root.M = 1
	c.RegionState = map[ir.HandlerKey][]*regions.StatePlan{key: {
		p, &wider,
		{Root: ir.HandlerKey{Address: 8}, Helper: "dead", Fill: &regions.FillPlan{}},
		{Root: ir.HandlerKey{Address: 9}, Scatter: &regions.ScatterPlan{}},
	}}
	c.Sources(map[string]bool{"kept": true})
	counts := c.PassCounts()
	for key, want := range map[string]int{"region-state": 1, "algorithm-loops": 1, "algorithm-fill": 0, "region-traversal": 1, "packed-runs": 0} {
		if got, ok := counts[key]; !ok || got != want {
			t.Errorf("%q got (%d,%t), want %d", key, got, ok, want)
		}
	}
	c.Sources(map[string]bool{})
	if c.PassCounts()["region-state"] != 0 {
		t.Fatal("stale helper after output filtering")
	}
}

func TestPackedCountsUseFinalEncoding(t *testing.T) {
	for _, n := range []int{1, 254, 510} {
		c := NewCompactCatalog()
		c.PackedNarrow = true
		ops := make([]CompactRunOp, n)
		for i := range ops {
			ops[i] = CompactRunOp{key: fmt.Sprint(i), body: "(void)cpu;"}
		}
		c.CompactRun(ops, nil)
		c.Sources(nil)
		counts := c.PassCounts()
		// Byte IDs end at 254. The 254th handler can use a short
		// extension, whereas a 510-handler table requires full IDs.
		want := 0
		if n == 254 {
			want = 1
		}
		if counts["packed-runs"] != 1 || counts["packed-narrow"] != want {
			t.Fatalf("%d handlers: %v", n, counts)
		}
		c.Sources(map[string]bool{})
		if c.PassCounts()["packed-runs"] != 0 {
			t.Fatal("counted unused runs")
		}
	}
}
