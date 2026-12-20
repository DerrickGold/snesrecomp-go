package codegen

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestPackedExecutorRanks(t *testing.T) {
	c := NewCompactCatalog()
	// Include every short ID and several that need an escape. A repeated
	// instruction in one run contributes twice, a duplicate run only once.
	const n = 257
	var ops []CompactRunOp
	for i := 0; i < n; i++ {
		ops = append(ops, CompactRunOp{key: fmt.Sprint(i), body: "cpu->A++;"})
	}
	ops = append(ops, ops[10], ops[10], ops[1])
	c.CompactRun(ops, nil)
	c.CompactRun(ops, nil)
	if c.PackedExecutor() != nil {
		t.Fatal("reported an executor before emission")
	}
	c.Sources(nil)
	r := c.PackedExecutor()
	if r == nil || len(r.HandlerUses) != n || r.PrimaryHandlers != n || r.SecondaryCalls || !r.AutoSplit {
		t.Fatalf("unsplit executor: %+v", r)
	}
	for i, count := range r.HandlerUses {
		if want := max(1, 3-i); count != want {
			t.Fatalf("rank %d: got %d uses, want %d", i, count, want)
		}
	}
	r.HandlerUses[0] = 999
	if c.PackedExecutor().HandlerUses[0] != 3 {
		t.Fatal("report aliases the catalog")
	}
	c.PackedFastCount = 253
	c.PackedSecondaryCalls = true
	h, _ := c.Sources(nil)
	split := c.PackedExecutor()
	if split == nil || len(split.HandlerUses) != n || split.PrimaryHandlers != 253 || !split.SecondaryCalls || split.AutoSplit || !strings.Contains(h, "#define SNESRECOMP_COMPACT_FAST_COUNT 253\n") {
		t.Fatalf("split executor: %+v", split)
	}
	c.Sources(map[string]bool{})
	if c.PackedExecutor() != nil {
		t.Fatal("stale report after all runs were discarded")
	}
}

func TestPackedExecutorRespectsPolicy(t *testing.T) {
	c := NewCompactCatalog()
	c.CompactRun([]CompactRunOp{{key: "a", body: "cpu->A++;"}, {key: "b", body: "cpu->X++;"}, {key: "b", body: "cpu->X++;"}}, nil)
	for _, tc := range []struct {
		fast      int
		placement *PackedPlacement
		family    bool
		calls     bool
	}{
		{1, nil, false, false}, {2, nil, false, true}, {253, nil, false, true},
		{0, &PackedPlacement{}, false, false}, {0, &PackedPlacement{}, true, false},
		{0, nil, true, false}, {253, nil, true, true},
	} {
		c.PackedFastCount, c.Placement, c.PackedFamilies, c.PackedSecondaryCalls = tc.fast, tc.placement, tc.family, tc.calls
		c.Sources(nil)
		r := c.PackedExecutor()
		want := 2
		if tc.fast == 1 {
			want = 1
		}
		wantAuto := tc.fast == 0 && tc.placement == nil
		if r == nil || !slices.Equal(r.HandlerUses, []int{2, 1}) || r.PrimaryHandlers != want || r.SecondaryCalls || r.AutoSplit != wantAuto {
			t.Errorf("settings %+v gave %+v", tc, r)
		}
	}
}

func TestPackedExecutorAfterWholeRunSelection(t *testing.T) {
	c := NewCompactCatalog()
	c.WholeRuns = 5
	a, b := wholeFixture(t, c, 5, nil), wholeFixture(t, c, 7, nil)
	c.Sources(nil)
	if c.PackedExecutor() == nil {
		t.Fatal("expected an executor before whole-run selection")
	}
	files := map[string]string{"unit": strings.Join([]string{a, a, b, b}, "\n")}
	h, _ := c.SourcesWithRunSites(nil, nil, files)
	if !strings.Contains(h, "WHOLE_SITES 4\n") || strings.Contains(h, "extern const uint8 sr_compact_run_data[") || c.PackedExecutor() != nil {
		t.Fatalf("entirely promoted runs should have no executor: %+v", c.PackedExecutor())
	}
}
