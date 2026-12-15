package regions

import (
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func highCompare(reg ir.Reg, value uint32, width int) []ir.Op {
	c, r := ir.Value{ID: 1}, ir.Value{ID: 2}
	return []ir.Op{ir.ConstI{Value: value, Width: width, Out: c}, ir.ReadReg{Reg: reg, Out: r}, ir.Alu{Kind: ir.Compare, LHS: r, RHS: c, Width: width}}
}

func TestLiftLoopLayout(t *testing.T) {
	x, bank := ir.X, byte(3)
	v := ir.Value{ID: 1}
	field := func(at uint32) ir.SegRef { return ir.SegRef{Kind: ir.AbsoluteBank, Offset: at, Index: &x} }
	b := block(0x8000)
	b.Body = [][]ir.Op{
		{ir.Read{Seg: ir.SegRef{Kind: ir.Long, Offset: 0x9000, Bank: &bank, Index: &x}, Width: 2, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}},
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: field(0x220), Src: v, Width: 1}},
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: field(0x200), Src: v, Width: 2}},
		{ir.IncReg{Reg: x, Delta: 2}},
		highCompare(x, 12, 2),
		{ir.CondBranch{Flag: ir.ZF}},
	}
	u := unit(b, ret(0x8050, false))
	link(u, 0, 1, ir.FlowNext)
	link(u, 0, 0, ir.FlowTaken)
	g := discover(t, u)
	p := g.Lift()
	if len(p.Loops) != 1 {
		t.Fatal(p.Loops)
	}
	l := p.Loops[0]
	if l.Header != 0 || l.Latch != 0 || l.Step != 2 || l.Induction == nil || *l.Induction != (Induction{Reg: x, Max: 10, Stride: 2}) {
		t.Fatalf("%+v", l)
	}
	if !slices.Contains(l.Patterns, "scatter") || len(l.Views) != 2 || *l.Views[0].Bank != bank {
		t.Fatal(l)
	}
	if v := l.Views[1]; v.Base != 0x200 || v.Stride != 2 || !slices.Equal(v.Fields, []DataField{{Width: 2, Writes: 1}, {Offset: 32, Width: 1, Writes: 1}}) {
		t.Fatal(v)
	}
	if f := p.FunctionViews(0); len(f) != 2 || f[1].Stride != 0 {
		t.Fatal(f)
	}
	// A post-tuning write can invalidate the recurrence even if layout is unchanged.
	g.Nodes[0].Body[0][1] = ir.WriteReg{Reg: x, Src: v}
	if l := g.Lift().Loops[0]; l.Induction != nil || l.Views[1].Stride != 0 {
		t.Fatal(l)
	}
}

func TestLiftNestedEffects(t *testing.T) {
	a := unit(call(0x8100, 0x9000, false), block(0x8103), ret(0x8105, false))
	a.Blocks[1].Body = [][]ir.Op{{ir.IncReg{Reg: ir.X, Delta: -2}}, {ir.CondBranch{Flag: ir.N}}}
	link(a, 0, 1, ir.FlowResume)
	link(a, 1, 2, ir.FlowNext)
	link(a, 1, 0, ir.FlowTaken)
	b := unit(call(0x9000, 0x9100, false), ret(0x9003, false))
	link(b, 0, 1, ir.FlowResume)
	c := unit(ret(0x9100, false))
	c.Blocks[0].Body = [][]ir.Op{{ir.IncReg{Reg: ir.Y, Delta: 1}}}
	g := discover(t, a, b, c)
	p := g.Lift()
	f := p.Functions[0]
	if f.Local.Defs.Has(ir.Y) || !f.Effects.Defs.Has(ir.Y) || f.Effects.Unknown || !f.Effects.Stack {
		t.Fatalf("%+v", f)
	}
	l := p.Loops[0]
	if !slices.Equal(l.Calls, []int{0}) || !l.Effects.Defs.Has(ir.Y) || l.Induction == nil || l.Induction.Max != 32767 {
		t.Fatalf("%+v", l)
	}
	leaf := &g.Nodes[len(g.Nodes)-1]
	leaf.Body[0][0] = ir.IncReg{Reg: ir.X, Delta: 1}
	if g.Lift().Loops[0].Induction != nil {
		t.Fatal("missed conflicting write in grandchild")
	}
	leaf.Body[0][0] = ir.Nop{}
	leaf.StateBarrier = true
	p = g.Lift()
	if !p.Functions[0].Effects.Unknown || !p.Loops[0].Effects.Unknown || p.Loops[0].Induction != nil {
		t.Fatal("unknown effect did not propagate")
	}
}

func TestLiftTypedExpressions(t *testing.T) {
	v, c, out := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.Value{ID: 3}
	b := ret(0x8000, false)
	b.Start.M, b.Last.M = 1, 1
	b.Body = [][]ir.Op{
		{ir.SetFlag{Flag: ir.C, Value: 1}},
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.ConstI{Value: 7, Width: 1, Out: c}, ir.Alu{Kind: ir.Add, LHS: v, RHS: c, Out: &out, Width: 1}, ir.WriteReg{Reg: ir.A, Src: out}},
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Shift{Kind: ir.ROL, Width: 1, Src: v, Out: out}, ir.WriteReg{Reg: ir.A, Src: out}},
		{ir.WriteReg{Reg: ir.A, Src: v}}, // temporary from prior instruction must not be visible
		{ir.Transfer{Source: ir.A, Destination: ir.Y}},
	}
	values := discover(t, unit(b)).Lift().Block(0).Values
	add, rotate, opaque, transfer := -1, -1, -1, -1
	for i, x := range values {
		for _, arg := range x.Args {
			if arg < 0 || arg >= i {
				t.Fatal(x)
			}
		}
		switch x.Op {
		case "add":
			add = i
			if x.Width != 1 || x.Instruction != 1 || x.Args[2] != 0 || values[0].Immediate != 1 || values[x.Args[3]].Reg != ir.DF {
				t.Fatal(x)
			}
		case "rol":
			rotate = i
			a, c := values[x.Args[0]], values[x.Args[1]]
			if c.Op != "flag" || c.Reg != ir.C || c.Args[0] != add || a.Op != "assign" || a.Args[0] != add || a.Args[1] != values[add].Args[0] {
				t.Fatal(x)
			}
		case "opaque":
			opaque = i
		case "transfer":
			transfer = i
			if x.Width != 2 || x.Args[0] <= opaque || values[x.Args[0]].Op != "input" {
				t.Fatal(x)
			}
		}
	}
	if !(0 < add && add < rotate && rotate < opaque && opaque < transfer) {
		t.Fatal(values)
	}
}
