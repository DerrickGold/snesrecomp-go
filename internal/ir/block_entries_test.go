package ir

import (
	"slices"
	"testing"
)

func TestBlockEntryPaths(t *testing.T) {
	all := []bool{true, true, true, true}
	check := func(f RoutineFlow, allowed, want []bool) {
		t.Helper()
		if got := f.RedundantEntries(allowed); !slices.Equal(got, want) {
			t.Fatalf("skip mask %v, want %v", got, want)
		}
	}
	f := leafDiamond()
	check(f, all, []bool{true, true, true, false})
	check(f, all[1:], nil)
	check(f, []bool{true, false, true, true}, []bool{true, false, true, false})
	f.Blocks[2].Exit.Edges[0] = FlowEdge{Kind: FlowNext, Target: 0, PC: f.Blocks[0].PC}
	check(f, all, []bool{false, true, false, false}) // A cycle cannot justify itself.
	f.Blocks[2].Exit.Opaque = true
	check(f, all, []bool{true, true, false, false}) // A pinned marker still overwrites the predecessor.
	f = leafDiamond()
	f.Blocks[2].Exit.Edges[0].Target = 15
	check(f, all, []bool{true, true, false, false})
	f = leafDiamond()
	f.Blocks[2].Instructions = nil
	check(f, all, []bool{true, true, true, false})
	f.Blocks[2].Instructions = [][]Op{{SepFlags{}}}
	f.Blocks[2].Exit.Edges[0].M = 1
	f.Blocks[3].M = 1
	check(f, all, []bool{true, false, true, false})
}

func TestBlockEntryObservers(t *testing.T) {
	for _, tc := range []struct {
		op   Op
		skip bool
	}{
		{Nop{}, true}, {RepFlags{}, true}, {ExchangeAccumulatorBytes{}, true},
		{Read{Seg: SegRef{Kind: WorkRAM}, Width: 1}, true},
		{Write{Seg: SegRef{Kind: WorkRAM}, Width: 2}, true},
		{Read{Seg: SegRef{Kind: WorkRAM}, Width: 1, SitePC: 1}, false},
		{Read{Seg: SegRef{Kind: WorkRAM, Offset: 0x1ffff}, Width: 2}, false},
		{Read{Seg: SegRef{Kind: Direct}, Width: 1}, false},
		{Write{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x2100}, Width: 2}, false},
		{PushReg{}, false}, {Call{}, false}, {Return{}, false}, {nil, false},
	} {
		f := leafDiamond()
		f.Blocks[2].Instructions = [][]Op{{tc.op}}
		if got := f.RedundantEntries([]bool{true, true, true, true}); got[2] != tc.skip {
			t.Errorf("%+v: got %v", tc.op, got)
		}
	}
}

func TestNestedAuditReason(t *testing.T) {
	f := nestedFixture()
	var child *LeafSummary
	lookup := func(uint32, uint8, uint8) *LeafSummary { return child }
	for _, tc := range []struct {
		s   *LeafSummary
		why string
	}{
		{nil, "missing-child"}, {&LeafSummary{Graph: &LeafGraph{Partial: true}}, "partial-child"},
		{&LeafSummary{Long: true}, "child-frame-or-width"},
		{&LeafSummary{Body: [][]Op{{IncReg{Reg: X, Delta: 1}}}}, ""},
	} {
		child = tc.s
		s, r := f.AnalyzeNested(lookup)
		if r.Reason != tc.why || (s != nil) != (tc.why == "") || (s != nil) != (f.ComposeNested(lookup) != nil) {
			t.Fatalf("wrong proof %+v", r)
		}
		if tc.s == nil && (r.Child == nil || *r.Child.Target != 0x818111) {
			t.Fatal("missing child identity")
		}
	}
	for _, tc := range []struct {
		op  Op
		why string
	}{
		{PushReg{}, "stack"}, {SepFlags{}, "status"}, {IncMem{}, "read-modify-write"},
		{Read{Seg: SegRef{Kind: Direct}, Width: 1, SitePC: 1}, "site-sensitive-read"},
		{Write{Seg: SegRef{Kind: AbsoluteBank, Offset: 0x2100}, Width: 2}, "absolute-unproven"},
	} {
		f.Blocks[0].Instructions[0] = []Op{tc.op}
		if got := f.SummaryObstacle(); got != tc.why {
			t.Errorf("got %q for %+v", got, tc.op)
		}
	}
}
