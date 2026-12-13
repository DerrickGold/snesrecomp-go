package ir

import (
	"slices"
	"testing"
)

func TestPlaceWholeRuns(t *testing.T) {
	inc := []RunRecord{{Ops: []Op{IncReg{Reg: X, Delta: 1}}}}
	in := []RunCandidate{
		{Records: inc, References: 4},
		{Records: inc, References: 2, InLoop: true},
		{Records: inc, References: 1},
		{Records: []RunRecord{{Ops: []Op{CondBranch{Flag: ZF}}}}, References: 100},
	}
	plans := []WholeRun{{Runs: []int{0}}, {Runs: []int{1}}, {Runs: []int{2}}, {Runs: []int{3}}}
	hints := []RunPriority{{}, {}, {Preferred: true, Secondary: 1}, {Preferred: true}}
	units := 4 + HandlerUnits(inc[0].Ops, 0)
	got, s := PlaceWholeRuns(plans, in, hints, 5, units*2)
	if len(got) != 2 || got[0].Runs[0] != 2 || got[1].Runs[0] != 0 || s != (PlacementStats{Candidates: 3, Helpers: 2, Units: units * 2, Sites: 5, Steps: 5, Secondary: 1}) {
		t.Fatalf("ranking, tie order or total changed: %v %+v", got, s)
	}
	if got, _ := PlaceWholeRuns(plans, in, hints, 1, units*3); len(got) != 1 {
		t.Fatal("ignored helper cap")
	}
	if got, _ := PlaceWholeRuns(plans, in, hints, 2, units-1); len(got) != 0 {
		t.Fatal("over budget")
	}
	if got, _ := PlaceWholeRuns(plans, in, nil, 2, units); len(got) != 0 {
		t.Fatal("accepted missing metadata")
	}
	extra := WholeRun{Runs: []int{0}, Parameters: []int{0, 1, 2}}
	if priced, _ := priceRun(extra, in, hints); priced != units+6+2*in[0].References {
		t.Fatal("missing argument cost", priced)
	}
}

func TestPlaceHandlers(t *testing.T) {
	d := []HandlerDemand{{0, 50}, {0, 50}, {1, 4}, {2, 5}, {13, 4}, {13, 4}, {99, 6}, {99, 0}, {2, 1}}
	want := []HandlerExchange{{2, 4}, {3, 5}}
	for _, n := range []int{0, 1, 2, 8} {
		if got := PlaceHandlers(d, 4, n); !slices.Equal(got, want[:min(n, 2)]) {
			t.Fatal(n, got)
		}
	}
	if got := PlaceHandlers([]HandlerDemand{{2, 5}, {2, 5}, {2, 4}}, 2, 1); len(got) != 0 {
		t.Fatal("neutral exchange", got)
	}
}
