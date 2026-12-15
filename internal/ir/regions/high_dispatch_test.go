package regions

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Each computed target is a separate decoder owner. Two owners decode the
// same exit locally. The other two have only a jump back to the common table.
func dispatchUnits(x uint8) []*Unit {
	const (
		page = 0x46
		done = 0x9c4670
	)
	f := pushedFixture([][]ir.Op{pushedImmediate(ir.And, 0x30)}, page, 0, 0x10, 0x20, 0x30)
	makeBlock := func(pc uint32, ops ...[]ir.Op) Block {
		b := block(pc)
		b.Start.M, b.Start.X = 1, x
		b.Body = ops
		b.PCs = make([]uint32, len(ops))
		for i := range ops {
			b.PCs[i] = pc + uint32(i)
		}
		b.Last = b.Start
		b.Last.Address = b.PCs[len(ops)-1]
		return b
	}
	n := f.graph.Nodes[0]
	table := makeBlock(n.Start.Address, n.Body...)
	table.Exit = ret(table.Last.Address, false).Exit
	back := func(pc uint32, ops ...[]ir.Op) Block {
		b := makeBlock(pc, append(ops, []ir.Op{ir.Goto{}})...)
		b.Exit.Edges = []ir.FlowEdge{{Kind: ir.FlowJump, Target: -1, PC: table.Start.Address, M: 1, X: x}}
		return b
	}

	v := ir.Value{ID: 1}
	load := func(seg ir.SegRef) []ir.Op {
		return []ir.Op{ir.Read{Seg: seg, Width: 1, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}}
	}
	y := ir.Y
	m := uint8(1)
	units := []*Unit{unit(table)}
	for _, target := range f.graph.Nodes[1:3] {
		pc := target.Start.Address
		// Leave before the status change preceding the unmatched pull.
		exit := makeBlock(done, []ir.Op{ir.SetFlag{Flag: ir.C}}, []ir.Op{ir.PullReg{Reg: ir.A, StaticM: &m}}, []ir.Op{ir.Return{}})
		exit.Exit = ret(exit.Last.Address, false).Exit
		u := unit(makeBlock(pc, []ir.Op{ir.CondBranch{Flag: ir.ZF, TakeIf: 1}}), back(pc+2), exit)
		link(u, 0, 1, ir.FlowNext)
		link(u, 0, 2, ir.FlowTaken)
		units = append(units, u)
	}
	// The lookup's low address byte is live, while the upper bytes and
	// all three bytes of the stream pointer must remain invariant.
	units = append(units, unit(back(f.graph.Nodes[3].Start.Address,
		load(ir.SegRef{Kind: ir.DPIndirectLong, Offset: 0x34}),
		load(ir.SegRef{Kind: ir.DPIndirectLong, Offset: 0x3b, Index: &y}))))
	units = append(units, unit(back(f.graph.Nodes[4].Start.Address,
		[]ir.Op{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Offset: 0x34}, Width: 1, Delta: 1}},
		[]ir.Op{ir.RepFlags{Mask: 0x20}},
		[]ir.Op{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x120, Index: &y}, Width: 2, Src: v}},
		[]ir.Op{ir.SepFlags{Mask: 0x20}})))
	return units
}

func TestDispatchPlansSharedLoopLocalExits(t *testing.T) {
	for _, x := range []uint8{0, 1} {
		units := dispatchUnits(x)
		g := discover(t, units...)
		prior := &StatePlan{Kind: "loop"}
		plans := map[ir.HandlerKey][]*StatePlan{units[1].Key: {prior}}
		g.DispatchPlans(plans)
		if len(plans) != 2 || len(g.State) != 2 || len(plans[units[1].Key]) != 2 || plans[units[1].Key][1] != prior {
			t.Fatalf("X=%d, expected two dispatch roots and preserved prior plan, got %v", x, plans)
		}
		var loop *DispatchLoop
		for _, u := range units[1:3] {
			p := plans[u.Key][0]
			if p.Dispatch == nil || p.Root != u.Key || !p.Binary || p.Owner != p.Header || p.StackBytes != 2 ||
				p.End != u.Blocks[2].Start || g.Nodes[p.Exit].Owner != p.Owner || g.Nodes[p.Exit].Start != p.End {
				t.Fatalf("wrong continuation for %v: %+v", u.Key, p)
			}
			if loop != nil && p.Dispatch.Loop != loop {
				t.Fatal("duplicated component for the other owner")
			}
			loop = p.Dispatch.Loop
			b := loop.Blocks[p.Dispatch.Entry]
			if b.Node != p.Owner || b.Taken != Leave || b.Branch == nil || loop.Blocks[b.Next].PC != u.Blocks[1].Start.Address {
				t.Fatal("entry or conditional edges lost", b)
			}
		}
		if len(loop.Blocks) != 7 || len(loop.Tables) != 1 || !maps.Equal(loop.Pages, map[uint32]byte{0x28: 0x46}) ||
			!slices.Equal(loop.Streams, []uint32{0x3b}) || !slices.Equal(loop.Lookups, []uint32{0x34}) ||
			loop.DirectFirst != 0x27 || loop.DirectEnd != 0x3e || loop.MirrorEnd != 0x121 {
			t.Fatalf("bad guard summary %+v", loop)
		}
		for site, table := range loop.Tables {
			b := loop.Blocks[site]
			if table.Slot != 0x27 || table.High != 0x46 || len(table.Targets) != 4 ||
				!reflect.DeepEqual(b.Body, units[0].Blocks[0].Body[:2]) || len(g.Nodes[b.Node].Body) != 4 {
				t.Fatal("the region must preserve STA and only replace PEI/RTS", table, b)
			}
			for i, u := range units[1:] {
				to, ok := table.Targets[byte(i*0x10)]
				if !ok || loop.Blocks[to].PC != u.Key.Address {
					t.Fatalf("misdirected command %d", i)
				}
			}
			store := loop.Blocks[table.Targets[0x30]]
			if !slices.Equal(store.Widths, []uint8{1, 1, 0, 0}) || !slices.Equal(store.XWidths, []uint8{x, x, x, x}) {
				t.Fatalf("wrong internal widths: %+v", store)
			}
		}
	}
}

func TestDispatchPlansStackWindow(t *testing.T) {
	for _, x := range []uint8{0, 1} {
		units := dispatchUnits(x)
		b := &units[4].Blocks[0]
		b.Body[0] = []ir.Op{ir.PushReg{Reg: ir.X, StaticX: &x}}
		b.Body[1] = []ir.Op{ir.PushReg{Reg: ir.Y, StaticX: &x}}
		b.Body[2] = []ir.Op{ir.PullReg{Reg: ir.Y, StaticX: &x}}
		b.Body[3] = []ir.Op{ir.PullReg{Reg: ir.X, StaticX: &x}}
		g := discover(t, units...)
		plans := map[ir.HandlerKey][]*StatePlan{}
		g.DispatchPlans(plans)
		if len(g.State) != 2 {
			t.Fatalf("X=%d, lost balanced pushes", x)
		}
		for _, plan := range g.State {
			if size := 2 * (2 - int(x)); plan.StackBytes != size || plan.Dispatch.Loop.StackBytes != size {
				t.Fatalf("X=%d stack peak should be %d", x, size)
			}
		}
	}
}

func TestDispatchPlansRejectAliasing(t *testing.T) {
	for _, tc := range []struct {
		name   string
		offset uint32
		width  int
	}{
		{"table page", 0x28, 1},
		{"word overlaps table page", 0x27, 2},
		{"lookup high", 0x35, 1},
		{"lookup bank", 0x36, 1},
		{"word overlaps lookup high", 0x34, 2},
		{"stream low", 0x3b, 1},
		{"stream high", 0x3c, 1},
		{"stream bank", 0x3d, 1},
		{"word overlaps stream", 0x3a, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			units := dispatchUnits(0)
			b := &units[4].Blocks[0]
			if tc.width == 1 {
				b.Body[0] = []ir.Op{ir.IncMem{Seg: ir.SegRef{Kind: ir.Direct, Offset: tc.offset}, Width: 1, Delta: 1}}
			} else {
				b.Body[2][1] = ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Offset: tc.offset}, Width: 2, Src: ir.Value{ID: 1}}
			}
			rejectDispatch(t, units)
		})
	}
}

func rejectDispatch(t *testing.T, units []*Unit) {
	t.Helper()
	g := discover(t, units...)
	plans := map[ir.HandlerKey][]*StatePlan{}
	g.DispatchPlans(plans)
	if len(plans) != 0 || len(g.State) != 0 {
		t.Fatalf("unsafe dispatch selected: %v", plans)
	}
}

func TestDispatchPlansRejectOpenComponent(t *testing.T) {
	for name, edit := range map[string]func([]*Unit){
		"distinct exit PCs": func(u []*Unit) {
			exit := &u[2].Blocks[2]
			exit.Start.Address += 4
			for i := range exit.PCs {
				exit.PCs[i] += 4
			}
			exit.Last.Address += 4
			exit.Exit = ret(exit.Last.Address, false).Exit
			u[2].Blocks[0].Exit.Edges[1].PC = exit.Start.Address
		},
		"no escape": func(u []*Unit) {
			for _, owner := range u[1:3] {
				owner.Blocks[0].Exit.Edges[1] = owner.Blocks[0].Exit.Edges[0]
				owner.Blocks[0].Exit.Edges[1].Kind = ir.FlowTaken
			}
		},
		"ordinary RTS": func(u []*Unit) {
			for _, unit := range u[1:3] {
				unit.Blocks[2].Body[1] = []ir.Op{ir.Nop{}}
			}
		},
		"closed sink":      func(u []*Unit) { u[3].Blocks[0].Exit.Edges[0].PC = u[3].Key.Address },
		"missing target":   func(u []*Unit) { u[3].Blocks[0].Exit.Edges[0].PC++ },
		"wrong external M": func(u []*Unit) { u[3].Blocks[0].Exit.Edges[0].M = 0 },
		"wrong external X": func(u []*Unit) { u[3].Blocks[0].Exit.Edges[0].X = 1 },
		"changed X":        func(u []*Unit) { u[4].Blocks[0].Body[3] = []ir.Op{ir.SepFlags{Mask: 0x30}} },
		"changed M":        func(u []*Unit) { u[4].Blocks[0].Body[3] = []ir.Op{ir.Nop{}} },
		"interior barrier": func(u []*Unit) { u[2].Blocks[1].StateBarrier = true },
		"status depth":     func(u []*Unit) { u[2].Blocks[1].PDepth = 1 },
		"unbalanced push": func(u []*Unit) {
			x := uint8(0)
			u[3].Blocks[0].Body[0] = []ir.Op{ir.PushReg{Reg: ir.Y, StaticX: &x}}
		},
		"incorrect push width": func(u []*Unit) {
			x := uint8(1)
			u[3].Blocks[0].Body[0] = []ir.Op{ir.PushReg{Reg: ir.X, StaticX: &x}}
			u[3].Blocks[0].Body[1] = []ir.Op{ir.PullReg{Reg: ir.X, StaticX: &x}}
		},
		"table STA overwrites lookup page": func(u []*Unit) {
			load := u[3].Blocks[0].Body[0][0].(ir.Read)
			load.Seg.Offset = 0x26
			u[3].Blocks[0].Body[0][0] = load
		},
		"word lookup crosses cached page": func(u []*Unit) {
			load := u[3].Blocks[0].Body[0][0].(ir.Read)
			load.Width = 2
			u[3].Blocks[0].Body[0][0] = load
		},
		"indexed bank spill": func(u []*Unit) {
			s := u[4].Blocks[0].Body[2][1].(ir.Write)
			s.Seg.Offset = 0x1fff
			u[4].Blocks[0].Body[2][1] = s
		},
		"unknown indirect store": func(u []*Unit) {
			s := u[4].Blocks[0].Body[2][1].(ir.Write)
			s.Seg.Kind, s.Seg.Offset = ir.DPIndirectLong, 0x35
			u[4].Blocks[0].Body[2][1] = s
		},
	} {
		t.Run(name, func(t *testing.T) {
			units := dispatchUnits(0)
			edit(units)
			rejectDispatch(t, units)
		})
	}
}

// The ordinary external tail would install this owner's PC in the dispatch
// recursion guard. Only table destinations update that record in the helper.
func TestDispatchPlansRejectUnlistedTailOwnerAtExit(t *testing.T) {
	units := dispatchUnits(0)
	tail := block(0x9c4651)
	tail.Start.M, tail.Last.M = 1, 1
	tail.Body = [][]ir.Op{{ir.Goto{}}}
	owner := unit(tail, units[1].Blocks[2])
	link(owner, 0, 1, ir.FlowJump)
	units[3].Blocks[0].Exit.Edges[0].PC = owner.Key.Address
	rejectDispatch(t, append(units, owner))
}

// The first table can reach the local continuation directly. The recurrent
// table uses another mask, so none of its targets consume the caller's stack.
// A Leave from the seed must never default to component block zero.
func TestDispatchPlansSeedCannotEnterAtLeave(t *testing.T) {
	units := dispatchUnits(0)
	second := units[0].Blocks[0]
	second.Start.Address += 0x10
	second.PCs = slices.Clone(second.PCs)
	for i := range second.PCs {
		second.PCs[i] += 0x10
	}
	second.Last.Address += 0x10
	second.Exit = ret(second.Last.Address, false).Exit
	second.Body = slices.Clone(second.Body)
	second.Body[0] = pushedImmediate(ir.And, 0x50)
	for _, u := range units[1:] {
		for _, b := range u.Blocks {
			for i, edge := range b.Exit.Edges {
				if edge.Target < 0 {
					b.Exit.Edges[i].PC = second.Start.Address
				}
			}
		}
	}
	// The seed masks to 00, 10, 20, 30. Command 20 is the terminal
	// block shared by the decoder contexts of commands 00 and 10.
	for _, u := range units[1:3] {
		exit := &u.Blocks[2]
		exit.Start = units[3].Key
		for i := range exit.PCs {
			exit.PCs[i] = exit.Start.Address + uint32(i)
		}
		exit.Last.Address = exit.PCs[len(exit.PCs)-1]
		exit.Exit = ret(exit.Last.Address, false).Exit
		u.Blocks[0].Exit.Edges[1].PC = exit.Start.Address
	}
	units[3] = unit(units[1].Blocks[2])
	// The recurrent mask gives 00, 10, 40, 50.
	for _, pc := range []uint32{0x9c4641, 0x9c4651} {
		b := units[1].Blocks[1]
		b.Start.Address, b.Last.Address, b.PCs = pc, pc, []uint32{pc}
		units = append(units, unit(b))
	}
	g := discover(t, append(units, unit(second))...)
	plans := map[ir.HandlerKey][]*StatePlan{}
	g.DispatchPlans(plans)
	if ps := plans[units[3].Key]; len(ps) != 0 {
		p := ps[0]
		t.Fatalf("seed terminal %06x entered as %06x", p.Root.Address, p.Dispatch.Loop.Blocks[p.Dispatch.Entry].PC)
	}
	for _, u := range units[1:3] {
		if ps := plans[u.Key]; len(ps) != 1 || ps[0].Dispatch == nil || ps[0].End != units[3].Key {
			t.Fatalf("lost safe recurrent target %06x", u.Key.Address)
		}
	}
}
