package regions

import (
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"testing"
)

func TestHeaderProfitability(t *testing.T) {
	a := ir.HandlerKey{Address: 0x8000}
	b := ir.HandlerKey{Address: 0x8000, M: 1}
	c := ir.HandlerKey{Address: 0x8001}
	profile := Profile{Limit: 1, Hits: map[ir.HandlerKey]uint32{a: 40, b: 40, c: 80}}
	plans := []*StatePlan{{Root: c, MultiExit: true, StackBytes: 3}, {Root: b, MultiExit: true}, {Root: a, Memory: &MemoryPlan{LocalState: true}}}
	hot, d := profile.rank(plans)
	if len(hot) != 1 || !hot[a] || d[1].Key != b || d[2].Key != c {
		t.Fatal(d)
	}
	profile.Hits[a] = 0
	hot, _ = profile.rank(plans)
	if !hot[b] {
		t.Fatal(hot)
	}
}
