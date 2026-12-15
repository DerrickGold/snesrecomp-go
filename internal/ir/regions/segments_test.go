package regions

import (
	"reflect"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestGraphStateSegmentsResumeAfterObserver(t *testing.T) {
	body := func(pc uint32) Block {
		n := block(pc)
		n.Body = nil
		for i := 0; i < 24; i++ {
			n.Body = append(n.Body, []ir.Op{ir.SetFlag{Flag: ir.C, Value: i & 1}})
		}
		return n
	}
	u := unit(body(1), block(2), body(3), ret(4, false), ret(5, false))
	u.Blocks[1].Body = [][]ir.Op{{ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x4210}, Width: 1}}}
	u.Blocks[2].Body = append(u.Blocks[2].Body, []ir.Op{ir.CondBranch{Flag: ir.N}})
	link(u, 0, 1, ir.FlowNext)
	link(u, 1, 2, ir.FlowNext)
	link(u, 2, 3, ir.FlowNext)
	link(u, 2, 4, ir.FlowTaken)
	g := discover(t, u)
	p := g.GraphPlans()[u.Key]
	if len(g.Loops) != 0 || len(p) != 2 || p[0].Kind != "linear" || p[0].End != u.Blocks[1].Start || p[1].Kind != "branch" || len(p[1].Exits) != 2 {
		t.Fatalf("expected two independent segments, got %+v %+v", p, g.Segments)
	}
	for _, part := range p {
		if len(part.Blocks) != 1 || part.LocalWrites != 48 || part.RemovedWrites != 46 {
			t.Fatal(part)
		}
	}
	if !reflect.DeepEqual(p, g.GraphPlans()[u.Key]) {
		t.Fatal("mutated borrowed operations")
	}
	u.Blocks[0].Body = u.Blocks[0].Body[:3]
	u.Blocks[4].PDepth = 1
	g = discover(t, u)
	if len(g.GraphPlans()[u.Key]) != 0 || g.Segments["cost"] == 0 {
		t.Fatalf("accepted short or incompatible exit %+v", g.Segments)
	}
}

func TestGraphStateKeepsNestedAndExplainsCuts(t *testing.T) {
	a, b, c := stateFixture()
	g := discover(t, a, b, c)
	original := g.StatePlans()[a.Key]
	plans := g.GraphPlans()[a.Key]
	if len(original) != 1 || !reflect.DeepEqual(original, plans) || g.Loops[0].Check.Result != "selected" {
		t.Fatalf("lost an existing specialization %+v", plans)
	}
	c.Blocks[0].StateBarrier = true
	g = discover(t, a, b, c)
	g.GraphPlans()
	if check := g.Loops[0].Check; check == nil || check.Result == "selected" || check.Cut == "" || check.CutPC != c.Key.Address {
		t.Fatalf("lost the first unsupported operation %+v", check)
	}
}

func TestGraphStateInnerCycleIsBounded(t *testing.T) {
	u := unit(block(0x8000), block(0x8004), block(0x8008), ret(0x800c, false))
	for i := 0; i < 3; i++ {
		u.Blocks[i].Body = [][]ir.Op{{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct}, Width: 1, Delta: 1}}, {ir.CondBranch{Flag: ir.ZF}}}
	}
	link(u, 0, 1, ir.FlowNext)
	link(u, 0, 3, ir.FlowTaken)
	link(u, 1, 2, ir.FlowNext)
	link(u, 1, 1, ir.FlowTaken)
	link(u, 2, 3, ir.FlowNext)
	link(u, 2, 0, ir.FlowTaken)
	g := discover(t, u)
	p := g.GraphPlans()[u.Key]
	if len(p) != 1 || p[0].Kind != "loop" || p[0].UndoWords != 3 || len(p[0].Exits) != 2 {
		t.Fatalf("missing bounded cycle: %+v", g.State)
	}
	for i, n := range p[0].Blocks {
		if n.Next == i && i != 0 || n.Taken == i && i != 0 {
			t.Fatal("unbounded internal write log")
		}
	}
}

func TestWorthCloningLocalRegions(t *testing.T) {
	for _, kind := range []string{"", "loop", "scatter", "dispatch"} {
		p := StatePlan{Kind: kind}
		if !p.WorthCloning() {
			t.Fatalf("filtered %q", kind)
		}
	}
	for _, kind := range []string{"linear", "branch"} {
		p := StatePlan{Kind: kind, Blocks: make([]StateNode, 2), Exits: make([]StateExit, 2), RemovedWrites: 100, LocalWrites: 128}
		// Local writes alone are already handled by the fallback graph.
		if p.WorthCloning() {
			t.Fatal("cloned for local writes alone")
		}
		p.CrossBlockWrites = 8
		if p.WorthCloning() {
			t.Fatal("did not charge the exits")
		}
		p.CrossBlockWrites++
		if !p.WorthCloning() {
			t.Fatal("discarded a profitable region")
		}
		p.CrossBlockWrites = 2
		p.Addresses = &AddressPlan{}
		if p.WorthCloning() {
			t.Fatal("ignored rollback")
		}
		p.Addresses.NoRetry = true
		if !p.WorthCloning() {
			t.Fatal("charged rollback on a proved region")
		}
		p.CrossBlockWrites = 1
		if p.WorthCloning() {
			t.Fatal("did not charge the blocks")
		}
	}
}
