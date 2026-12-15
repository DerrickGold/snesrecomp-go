package regions

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestRecoveryUsesOnlyTypedOwnerLabels(t *testing.T) {
	key := func(pc uint32) ir.HandlerKey { return ir.HandlerKey{Address: pc} }
	g := Graph{Nodes: []Node{
		{Start: key(0x8000), Next: []int{1, 4}},
		{Start: key(0x8004)},
		{Start: key(0x9000), Owner: 2, Next: []int{3, 4}},
		{Start: key(0x8007)},
		{Start: key(0x8009)},
	}}
	plan := func() *StatePlan {
		p := &StatePlan{Exit: 3, Root: g.Nodes[0].Start, End: g.Nodes[3].Start, Blocks: []StateNode{
			{Node: 0, Branch: &ir.CondBranch{Flag: ir.C}, Next: 1, Taken: Retry},
			{Node: 1, CallBytes: 2, Next: 2, Taken: Retry},
			{Node: 2, Depth: 1, StackIn: 2, StackOut: 2, Branch: &ir.CondBranch{Flag: ir.C}, Next: Leave, Taken: Retry},
		}}
		g.recover(p)
		return p
	}
	p := plan()
	if len(p.Exits) != 3 || p.Exits[0].Node != 3 || p.Exits[1].Node != 4 || p.Exits[2].Node != 1 ||
		p.Blocks[0].Taken != Leave-1 || p.Blocks[2].Taken != Retry || p.Recovery.Restarts[1] != 3 {
		t.Fatalf("invalid exits %+v recovery %+v", p.Exits, p.Recovery)
	}
	for _, bad := range []Node{
		{Start: key(0x8009), Owner: 2}, {Start: key(0x18009)}, {Start: key(0x8009), PDepth: 1},
		{Start: ir.HandlerKey{Address: 0x8009, M: 1}}, {Start: ir.HandlerKey{Address: 0x8009, X: 1}},
	} {
		g.Nodes[4] = bad
		if plan().Blocks[0].Taken != Retry {
			t.Fatalf("accepted incompatible target %+v", bad)
		}
	}
	g.Nodes[1].PStack = 1
	if len(plan().Recovery.Restarts) != 0 {
		t.Fatal("restarted at a nonempty status stack")
	}
}

func TestCheckpointKeepsLiveDefinitions(t *testing.T) {
	// The carry at the end of block 0 is normally killed in block 1, but
	// must be available if speculation resumes at block 1.
	makePlan := func(restart bool) *StatePlan {
		p := &StatePlan{Recovery: &RecoveryPlan{}}
		if restart {
			p.Recovery.Restarts = map[int]int{1: 2}
		}
		for i := range 2 {
			raw := []ir.Op{ir.SetFlag{Flag: ir.C, Value: i}}
			e, ok := ir.RegionInstruction(raw, 0, 0)
			if !ok {
				t.Fatal("fixture")
			}
			b := StateNode{Body: [][]ir.Op{raw}, effects: []ir.RegionEffect{e}, Next: 1, Taken: Retry}
			if i == 1 {
				b.Next = Leave
			}
			p.Blocks = append(p.Blocks, b)
		}
		p.solveState()
		return p
	}
	if len(makePlan(false).Blocks[0].Body[0]) != 0 || len(makePlan(true).Blocks[0].Body[0]) != 1 {
		t.Fatal("checkpoint not visible to liveness")
	}
}

func TestAffineIterationJoins(t *testing.T) {
	x := ir.X
	load := []ir.Op{ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: &x, Offset: 4}, Width: 2}}
	p := StatePlan{Recovery: &RecoveryPlan{}, Outputs: ir.ChangedX, Blocks: []StateNode{
		{Next: 1, Taken: 3, Branch: &ir.CondBranch{}},
		{Next: 2, Body: [][]ir.Op{{ir.IncReg{Reg: x, Delta: 1}}}},
		{Next: 0, Body: [][]ir.Op{load}},
		{Next: 2, Body: [][]ir.Op{{ir.IncReg{Reg: x, Delta: -1}}}},
	}}
	p.PlanAddresses()
	a := p.Addresses
	if !a.NoRetry || !a.Affine || len(a.Entry) != 0 || len(a.Iteration) != 1 || !a.Access(2, 0, 0).BusRead {
		t.Fatal(a)
	}
	w := a.Iteration[0]
	if w.First != 4 || w.End != 8 || w.Bias != 1 || !w.Bounded || w.Upper != 65534 {
		t.Fatal(w)
	}
	// Both predecessors must prove a displacement.
	p.Blocks[3].Body[0] = []ir.Op{ir.Transfer{Source: ir.A, Destination: x}}
	p.PlanAddresses()
	if p.Addresses.NoRetry || p.Addresses.Affine || p.Addresses.Access(2, 0, 0).Covered {
		t.Fatal("accepted unknown index")
	}
}

func TestPartialRegionKeepsOnlySafeIncrementBounds(t *testing.T) {
	x := ir.X
	read := func(offset uint32) []ir.Op {
		return []ir.Op{ir.Read{Seg: ir.SegRef{Kind: ir.Direct, Index: &x, Offset: offset}, Width: 1}}
	}
	p := StatePlan{Recovery: &RecoveryPlan{}, Outputs: ir.ChangedX, StackBytes: 2, Blocks: []StateNode{
		{Next: Leave, Body: [][]ir.Op{read(4), {ir.IncReg{Reg: x, Delta: 1}}, read(3), read(4), {ir.IncReg{Reg: x, Delta: -1}}, read(0)}},
	}}
	p.PlanAddresses()
	a := p.Addresses
	if a.NoRetry || a.Affine || !a.Access(0, 2, 0).Covered || a.Access(0, 3, 0).Covered || a.Access(0, 5, 0).Covered {
		t.Fatal(a)
	}
}

func TestIndexStepThroughAccumulator(t *testing.T) {
	for _, index := range []ir.Reg{ir.X, ir.Y} {
		for _, narrow := range []uint8{0, 1} {
			for _, kind := range []ir.AluKind{ir.Add, ir.Sub} {
				width := 2 - int(narrow)
				k, l, r := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.Value{ID: 3}
				step, carry := 7, 0
				if kind == ir.Sub {
					step, carry = -step, 1
				}
				p := StatePlan{Root: ir.HandlerKey{X: narrow}, Recovery: &RecoveryPlan{}, Binary: true, Outputs: ir.ChangedX | ir.ChangedY}
				returnReg := ir.Transfer{Source: ir.A, Destination: index}
				b := StateNode{Next: Leave, Widths: []uint8{narrow, narrow, narrow, narrow, narrow}, Body: [][]ir.Op{
					{ir.Transfer{Source: index, Destination: ir.A}},
					{ir.SetFlag{Flag: ir.C, Value: carry}},
					{ir.ConstI{Value: 7, Width: width, Out: k}, ir.ReadReg{Reg: ir.A, Out: l}, ir.Alu{Kind: kind, LHS: l, RHS: k, Width: width, Out: &r}, ir.WriteReg{Reg: ir.A, Src: r}},
					{returnReg},
					{ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: &index}, Width: width}},
				}}
				if got := p.indexStep(b, 3, returnReg); got != step {
					t.Fatalf("%s %d %s displacement %d", index, narrow, kind, got)
				}
				p.Blocks = []StateNode{b}
				p.PlanAddresses()
				if !p.Addresses.Affine || !p.Addresses.NoRetry || !p.Addresses.Access(0, 4, 0).Covered {
					t.Fatalf("no affine window %+v", p.Addresses)
				}
				b.Body[1][0] = ir.SetFlag{Flag: ir.C, Value: 1 - carry}
				if p.indexStep(b, 3, returnReg) != 0 {
					t.Fatal("wrong carry polarity")
				}
				b.Body[1][0] = ir.SetFlag{Flag: ir.C, Value: carry}
				b.Widths[0] = 1 - narrow
				if p.indexStep(b, 3, returnReg) != 0 {
					t.Fatal("mixed widths")
				}
				b.Widths[0] = narrow
				p.Binary = false
				if p.indexStep(b, 3, returnReg) != 0 {
					t.Fatal("decimal may be set")
				}
			}
		}
	}
}
