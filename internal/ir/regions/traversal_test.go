package regions

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestTraversalKeepsOriginalOnDecline(t *testing.T) {
	a, b, c := stateFixture()
	for i := range a.Blocks {
		a.Blocks[i].PDepth = 1
		a.Blocks[i].PStack = 2
	}
	x := ir.X
	v := ir.Value{ID: 1}
	read := ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: &x, Offset: 0x8000}, Width: 2, Out: v}
	c.Blocks[0].Body = append([][]ir.Op{{read, ir.WriteReg{Reg: ir.A, Src: v}}}, c.Blocks[0].Body...)
	g := discover(t, a, b, c)
	if len(g.ResumePlans(false)) != 0 {
		t.Fatal("unexpected change to legacy selection")
	}
	p := g.TraversalPlans(false)[a.Key]
	if len(p) != 1 || p[0].PDepth != 1 || p[0].PStack != 2 || p[0].Traversal == nil || p[0].Traversal.TableReads != 2 || !p[0].Addresses.NoRetry || p[0].MaxDepth != 2 {
		t.Fatalf("nested read plan: %+v", g.Loops)
	}
	// Neither an unmatched PHP context nor a site-sensitive read can use
	// the new unchecked path.
	a.Blocks[3].PStack = 1
	if len(discover(t, a, b, c).TraversalPlans(false)) != 0 {
		t.Fatal("different saved status accepted")
	}
	a.Blocks[3].PStack = 2
	read.SitePC = 1
	c.Blocks[0].Body[0][0] = read
	if len(discover(t, a, b, c).TraversalPlans(false)) != 0 {
		t.Fatal("site-sensitive read accepted")
	}
}

func TestHeaderIndexThroughGuestStack(t *testing.T) {
	width := uint8(0)
	push := func(r ir.Reg) []ir.Op { return []ir.Op{ir.PushReg{Reg: r, StaticX: &width}} }
	pull := []ir.Op{ir.PullReg{Reg: ir.X, StaticX: &width}}
	p := StatePlan{Blocks: []StateNode{
		{Body: [][]ir.Op{push(ir.X)}, StackOut: 2, CallBytes: 2, Next: 1, Taken: Retry},
		{StackIn: 4, StackOut: 4, Body: [][]ir.Op{{ir.IncReg{Reg: ir.X, Delta: 1}}}, Next: 2, Taken: 3},
		{StackIn: 4, StackOut: 4, Next: 4, Taken: Retry},
		{StackIn: 4, StackOut: 4, Next: 4, Taken: Retry},
		{StackIn: 2, Body: [][]ir.Op{pull}, Next: 5, Taken: Retry},
		{Next: 0, Taken: Leave},
	}}
	if in := p.indexInputs(); in[4].changed&ir.ChangedX == 0 || in[5].changed&ir.ChangedX != 0 {
		t.Fatal("missing restoration after the call")
	}
	// One predecessor saved a different register at the same stack depth.
	p.Blocks[0].Body = nil
	p.Blocks[1].StackIn = 0
	p.Blocks[1].Body = nil
	p.Blocks[2].StackIn, p.Blocks[3].StackIn = 0, 0
	p.Blocks[2].Body, p.Blocks[3].Body = [][]ir.Op{push(ir.X)}, [][]ir.Op{push(ir.Y)}
	if p.indexInputs()[5].changed&ir.ChangedX == 0 {
		t.Fatal("restored X from inconsistent stack images")
	}
}

func TestIndexSetupAcrossBlocks(t *testing.T) {
	v := ir.Value{ID: 1}
	seed := []ir.Op{ir.ConstI{Out: v, Value: 6, Width: 2}, ir.WriteReg{Reg: ir.X, Src: v}}
	g := Graph{Nodes: []Node{{Body: [][]ir.Op{seed}, Next: []int{1}}, {Body: [][]ir.Op{{ir.Nop{}}}, Next: []int{2}}, {}}}
	if id, _ := g.setupIndex(0, 2); id != 0 {
		t.Fatal("lost seed across basic blocks")
	}
	g.Nodes[1].Body = [][]ir.Op{{ir.Transfer{Destination: ir.X, Source: ir.A}}}
	if id, _ := g.setupIndex(0, 2); id >= 0 {
		t.Fatal("stale literal")
	}
	g.Nodes[1].Next = []int{0}
	if id, _ := g.setupIndex(0, 2); id >= 0 {
		t.Fatal("cyclic setup")
	}
}

func TestTraversalNoMapperRetry(t *testing.T) {
	g := Graph{}
	r := ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0xfffe}, Width: 2}
	b := StateNode{Body: [][]ir.Op{{r}}, Next: Leave, Taken: Retry}
	p := StatePlan{Blocks: []StateNode{b}}
	if !g.planTraversal(&p, false, nil) {
		t.Fatal("bounded table word declined")
	}
	p.Blocks[0].Branch = &ir.CondBranch{Flag: ir.ZF}
	if g.planTraversal(&p, false, nil) {
		t.Fatal("mapper read could be repeated after a cut")
	}
	p.Blocks[0].Branch = nil
	p.Recovery = &RecoveryPlan{Restarts: map[int]int{1: 1}}
	if g.planTraversal(&p, true, nil) {
		t.Fatal("nested cycle with rollback")
	}
	p.Recovery = nil
	r.Seg.Offset++
	p.Blocks[0].Body[0][0] = r
	if g.planTraversal(&p, false, nil) {
		t.Fatal("wrapping table word accepted")
	}
}

func TestLookupRechecksRollover(t *testing.T) {
	value, y := ir.Value{ID: 1}, ir.Y
	direct := ir.SegRef{Kind: ir.Direct, Offset: 2}
	ptr := ir.SegRef{Kind: ir.DPIndirect, Index: &y}
	p := LookupPlan{LookupChain: LookupChain{Bank: 0x7f, DPBytes: 4}, Guards: []uint32{3}, Blocks: []LookupBlock{
		{Next: 1, Taken: -1},
		{Next: 2, Taken: -1, Body: [][]ir.Op{
			{ir.Read{Seg: direct, Width: 2, Out: value}, ir.WriteReg{Reg: y, Src: value}},
			{ir.Read{Seg: ptr, Width: 2, Out: value}},
		}},
		{Next: 1, Taken: -1, Body: [][]ir.Op{{ir.ConstI{Out: value, Value: 255, Width: 1}, ir.Write{Seg: direct, Width: 1, Src: value}}}},
	}}
	if !p.prove() {
		t.Fatal("safe low-byte rollover rejected")
	}
	direct.Offset++
	p.Blocks[2].Body[0][1] = ir.Write{Seg: direct, Width: 1, Src: value}
	if p.prove() {
		t.Fatal("partial overlap on a backedge carried outside WRAM")
	}
	p.Blocks[2].Body = nil
	p.Guards = nil
	if p.prove() {
		t.Fatal("unbounded $7f pointer crosses the mirror")
	}
	p.Bank = 0x7e
	if !p.prove() {
		t.Fatal("7e to 7f is still WRAM")
	}
}

func TestLookupPlansRequireWholeProof(t *testing.T) {
	v, u, out := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.Value{ID: 3}
	y := ir.Y
	load := func(k ir.SegKind, off uint32) []ir.Op {
		return []ir.Op{ir.Read{Seg: ir.SegRef{Kind: k, Offset: off, Index: &y}, Out: v, Width: 2}, ir.WriteReg{Reg: ir.A, Src: v}}
	}
	key := ir.HandlerKey{Address: 0x123456}
	body := [][]ir.Op{
		{ir.PushReg{Reg: ir.P}},
		{ir.PushEffectiveAddress{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x7f}}},
		{ir.PullReg{Reg: ir.DB}},
		{ir.ConstI{Value: 0, Width: 2, Out: v}, ir.WriteReg{Reg: y, Src: v}},
		load(ir.DPIndirect, 8),
		{ir.ConstI{Value: 7, Width: 2, Out: v}, ir.ReadReg{Reg: ir.A, Out: u}, ir.Alu{Kind: ir.And, LHS: u, RHS: v, Width: 2, Out: &out}, ir.WriteReg{Reg: ir.A, Src: out}},
		{ir.Transfer{Source: ir.A, Destination: y}},
		load(ir.AbsoluteBank, 0x6000),
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Offset: 0x20}, Width: 2, Src: v}},
		load(ir.DPIndirect, 0x20),
		{ir.PullReg{Reg: ir.DB}}, {ir.PullReg{Reg: ir.P}}, {ir.Return{}},
	}
	g := Graph{Nodes: []Node{{Start: key, Return: "rts", Body: body}}}
	p := g.LookupPlans()[key]
	if p == nil || p.Bank != 0x7f || p.DPBytes != 0x22 || len(g.LoweredLookups) != 1 || p.FinalPC != key.Address {
		t.Fatalf("missing scalar proof: %+v", p)
	}
	g.Nodes[0].Boundary = "conditional_hook"
	if len(g.LookupPlans()) != 0 || len(g.LoweredLookups) != 0 {
		t.Fatal("bypassed an adapter hook")
	}
	g.Nodes[0].Boundary = ""
	body[7] = load(ir.AbsoluteBank, 0xfffe)
	g.DescribePatterns()
	if len(g.Lookups) != 1 || len(g.LookupPlans()) != 0 {
		t.Fatal("report candidate was confused with a safe table range")
	}
	body[7] = load(ir.AbsoluteBank, 0x6000)
	body[7][0] = ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x6000, Index: &y}, Width: 2, Out: v, SitePC: 0x123456}
	if len(g.LookupPlans()) != 0 {
		t.Fatal("site-sensitive read bypassed")
	}
}

// A register compared at the latch can have been incremented before a
// different cursor. Its header value must survive every callee first.
func TestTraversalSeparatedCounter(t *testing.T) {
	v := ir.Value{ID: 1}
	x, y := ir.X, ir.Y
	a := unit(block(0x8000), call(0x8003, 0x9000, false), block(0x8006), ret(0x8010, false))
	a.Blocks[0].Body = [][]ir.Op{{ir.ConstI{Out: v, Width: 2, Value: 2}, ir.WriteReg{Reg: y, Src: v}}}
	a.Blocks[1].Body = [][]ir.Op{{*a.Blocks[1].Exit.Call}}
	a.Blocks[2].Body = [][]ir.Op{{ir.IncReg{Reg: y, Delta: 2}}, {ir.IncReg{Reg: x, Delta: 1}}, highCompare(y, 12, 2), {ir.CondBranch{Flag: ir.ZF}}}
	link(a, 0, 1, ir.FlowNext)
	link(a, 1, 2, ir.FlowResume)
	link(a, 2, 3, ir.FlowNext)
	link(a, 2, 1, ir.FlowTaken)
	b := unit(ret(0x9000, false))
	b.Blocks[0].Body = [][]ir.Op{{ir.Read{Out: v, Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: &y, Offset: 0x8100}, Width: 2}, ir.WriteReg{Reg: ir.A, Src: v}}, {ir.SetFlag{Flag: ir.C}}, {*b.Blocks[0].Exit.Return}}
	get := func() *Induction {
		g := discover(t, a, b)
		plans := g.TraversalPlans(false)[a.Key]
		if len(plans) == 0 || plans[0].Traversal == nil {
			return nil
		}
		return plans[0].Traversal.Index
	}
	if ind := get(); ind == nil || *ind != (Induction{Reg: y, Min: 2, Max: 10, Stride: 2}) {
		t.Fatalf("lost step around second cursor: %+v", ind)
	}
	b.Blocks[0].Body[1][0] = ir.Transfer{Source: ir.A, Destination: y}
	if get() != nil {
		t.Fatal("clobbered callee index retained")
	}
	b.Blocks[0].Body[1][0] = ir.SetFlag{Flag: ir.C}
	a.Blocks[2].Body[1][0] = ir.Transfer{Source: x, Destination: y}
	if get() != nil {
		t.Fatal("moved comparison over conflicting write")
	}
}
