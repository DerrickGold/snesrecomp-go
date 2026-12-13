package ir

import (
	"reflect"
	"slices"
	"testing"
)

func TestCachePlan(t *testing.T) {
	limits := CacheLimits{256, 128, 32, 2, 32}
	rs := []CacheRecord{{3, 16, true}, {1, 8, true}, {10, 24, false}, {2, 8, true}, {8, 32, true}}
	g := CacheGraph{Loops: [][]uint32{{1, 2, 10}, {2, 3}}, Calls: map[uint32][]uint32{2: {10, 10}, 3: {10, 1}}}
	plan, err := PlanNativeCache(g, rs, limits)
	if err != nil || !slices.Equal(plan.Selected, []uint32{1, 2, 3}) || plan.RecordBytes != 32 || len(plan.Groups) != 2 {
		t.Fatalf("%v %+v", err, plan)
	}
	first := plan.Groups[0]
	if !first.Loop || first.InstructionLines != 5 || first.DataLines != 1 || first.Callees != 1 {
		t.Fatalf("%+v", first)
	}
	slices.Reverse(rs)
	slices.Reverse(g.Loops)
	other, err := PlanNativeCache(g, rs, limits)
	if err != nil || !reflect.DeepEqual(plan, other) {
		t.Fatal("order changed placement")
	}
	// Both budgets are per window. A failed window must leave the rest eligible.
	for _, which := range []string{"instruction_limit", "data_limit", "record_budget"} {
		l := limits
		switch which {
		case "instruction_limit":
			l.InstructionBytes = 128
		case "data_limit":
			l.InstructionBytes = 512
			g.Calls[1] = []uint32{20, 21, 22, 23}
		case "record_budget":
			l.Budget = 31
			delete(g.Calls, 1)
		}
		p, err := PlanNativeCache(g, rs, l)
		if err != nil || len(p.Groups) != 2 {
			t.Fatalf("%+v %v", p, err)
		}
		for _, group := range p.Groups {
			if group.Loop && group.Decision != which {
				t.Fatalf("%s: %+v", which, group)
			}
		}
		if which != "record_budget" && !slices.Equal(p.Selected, []uint32{8}) {
			t.Fatalf("%+v", p)
		}
	}
}

func TestCachePlanInvalidInputs(t *testing.T) {
	g := CacheGraph{}
	good := CacheLimits{128, 128, 32, 1, 1}
	r := CacheRecord{1, 1, true}
	for _, rs := range [][]CacheRecord{nil, {r, r}, {{1, -1, true}}, {{0x1000000, 1, true}}, {{1, 1, false}}} {
		if _, err := PlanNativeCache(g, rs, good); err == nil {
			t.Fatalf("accepted %+v", rs)
		}
	}
	for _, l := range []CacheLimits{{}, {128, 128, 3, 1, 1}, {128, 63, 32, 1, 1}, {128, 128, 32, 0, 1}, {128, 128, 32, 1, -1}} {
		if _, err := PlanNativeCache(g, []CacheRecord{r}, l); err == nil {
			t.Fatalf("accepted %+v", l)
		}
	}
}
