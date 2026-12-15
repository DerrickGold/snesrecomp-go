package regions

import (
	"reflect"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Two different calls to a common routine, each with its own long child.
// The same return instruction must reach different caller continuations.
func stateFixture() (*Unit, *Unit, *Unit) {
	a := unit(call(0x8100, 0x9000, false), call(0x8103, 0x9000, false), block(0x8106), ret(0x8108, false))
	link(a, 0, 1, ir.FlowResume)
	link(a, 1, 2, ir.FlowResume)
	link(a, 2, 3, ir.FlowNext)
	link(a, 2, 0, ir.FlowTaken)
	b := unit(call(0x9000, 0x129000, true), ret(0x9004, false))
	link(b, 0, 1, ir.FlowResume)
	c := unit(ret(0x129000, true))
	for _, u := range []*Unit{a, b, c} {
		for i := range u.Blocks {
			n := &u.Blocks[i]
			var last ir.Op = ir.CondBranch{Flag: ir.C, TakeIf: 1}
			if n.Exit.Call != nil {
				last = *n.Exit.Call
			}
			if n.Exit.Return != nil {
				last = *n.Exit.Return
			}
			n.Body = [][]ir.Op{{ir.SetFlag{Flag: ir.C, Value: i & 1}}, {last}}
		}
	}
	return a, b, c
}

func TestWholeRegionState(t *testing.T) {
	a, b, c := stateFixture()
	g := discover(t, a, b, c)
	plans := g.StatePlans()[a.Key]
	if len(plans) != 1 {
		t.Fatalf("no plan: %+v", g.Loops)
	}
	p := plans[0]
	if p.StackBytes != 5 || p.MaxDepth != 2 || p.Calls != 4 || len(p.Blocks) != 9 ||
		p.CrossBlockWrites != 16 || p.RemovedWrites != 16 || p.LocalWrites != 18 || p.Inputs != ir.ChangedP || p.Outputs != ir.ChangedC|ir.ChangedP {
		t.Fatalf("wrong state: %+v", p)
	}
	for i, v := range p.Blocks {
		if i < 8 && (v.Next != i+1 || len(v.Body[0]) != 0) {
			t.Fatalf("block %d: %+v", i, v)
		}
	}
	if p.Blocks[8].Taken != 0 || p.Blocks[8].Next != Leave || len(p.Blocks[8].Body[0]) != 1 {
		t.Fatal("missing final branch or live C")
	}
	if !reflect.DeepEqual(g.Nodes[0].Body, a.Blocks[0].Body) || len(g.Nodes[0].Body[0]) != 1 ||
		!reflect.DeepEqual(g.StatePlans()[a.Key][0], p) {
		t.Fatal("mutated fallback or unstable state plan")
	}
}

func TestRegionStateBoundaries(t *testing.T) {
	for name, edit := range map[string]func(*Block){
		"watch":        func(b *Block) { b.StateBarrier = true },
		"hook":         func(b *Block) { b.Boundary = "hook" },
		"unbalanced":   func(b *Block) { w := uint8(0); b.Body[0] = []ir.Op{ir.PushReg{Reg: ir.X, StaticX: &w}} },
		"return alias": func(b *Block) { w := uint8(0); b.Body[0] = []ir.Op{ir.PullReg{Reg: ir.X, StaticX: &w}} },
		"width":        func(b *Block) { b.Body[0] = []ir.Op{ir.SepFlags{Mask: 0x20}} },
		"unsupported":  func(b *Block) { b.Body[0] = []ir.Op{ir.Stop{Wait: true}} },
		"sensitive": func(b *Block) {
			b.Body[0] = []ir.Op{ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x4210}, Width: 1}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			a, b, c := stateFixture()
			edit(&c.Blocks[0])
			if plans := discover(t, a, b, c).StatePlans(); len(plans) != 0 {
				t.Fatal("skipped barrier in nested child")
			}
		})
	}
}

func TestRegionStackPeakAndWidth(t *testing.T) {
	a, b, c := stateFixture()
	w := uint8(1)
	c.Blocks[0].Body = append([][]ir.Op{{ir.SepFlags{Mask: 0x20}}, {ir.PushReg{Reg: ir.A, StaticM: &w}}, {ir.PullReg{Reg: ir.A, StaticM: &w}}, {ir.RepFlags{Mask: 0x20}}}, c.Blocks[0].Body...)
	plans := discover(t, a, b, c).StatePlans()[a.Key]
	if len(plans) != 1 || plans[0].StackBytes != 6 || !reflect.DeepEqual(plans[0].Blocks[2].Widths, []uint8{0, 1, 1, 1, 0}) {
		t.Fatalf("wrong widths: %+v", plans)
	}
}
