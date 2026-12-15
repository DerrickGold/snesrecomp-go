package regions

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestFillLoop(t *testing.T) {
	x := ir.X
	v := ir.Value{ID: 1}
	loop := func() Block {
		b := block(0x899e)
		b.Last.Address = 0x89a7
		b.Body = [][]ir.Op{
			{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Index: &x}, Src: v, Width: 2}},
			{ir.IncReg{Reg: x, Delta: 1}},
			{ir.IncReg{Reg: x, Delta: 1}},
			{ir.IncReg{Reg: x, Delta: 1}},
			{ir.IncReg{Reg: x, Delta: 1}},
			highCompare(x, 0x400, 2),
			{ir.CondBranch{Flag: ir.ZF}},
		}
		return b
	}
	run := func(b Block) *StatePlan {
		u := unit(b, ret(0x89a9, false))
		link(u, 0, 1, ir.FlowNext)
		link(u, 0, 0, ir.FlowTaken)
		g := discover(t, u)
		for _, p := range g.MemoryPlans(true)[u.Key] {
			if p.Fill != nil {
				t.Fatal("unexpected fill without algorithm selection")
			}
		}
		ps := g.AlgorithmPlans()
		g.FillPlans()
		for _, p := range ps[u.Key] {
			if p.Fill != nil {
				return p
			}
		}
		return nil
	}
	want := FillPlan{Index: x, Flag: ir.ZF, Step: 4, Width: 2, Limit: 0x400, Source: ir.A, Kind: ir.Direct}
	p := run(loop())
	if p == nil || *p.Fill != want {
		t.Fatalf("expected counted word fill, got %+v", p)
	}
	if w := p.Traversal.Entry[0]; w.End != 1022 || !w.Write || p.Traversal.Index.Max != 1020 || p.Traversal.Index.Stride != 4 {
		t.Fatalf("unsafe bounds %+v", p.Traversal)
	}
	literal := loop()
	literal.Body[0][0] = ir.ConstI{Value: 0x1234, Width: 1, Out: v}
	if p := run(literal); p == nil || p.Fill.Source != "" || p.Fill.Value != 0x34 {
		t.Fatal("lost literal narrowing before the word store")
	}
	for name, mutate := range map[string]func(*Block){
		"varying-source": func(b *Block) { b.Body[0][0] = ir.ReadReg{Reg: x, Out: v} },
		"unrelated-step": func(b *Block) { b.Body[3][0] = ir.IncReg{Reg: ir.Y, Delta: 1} },
		"extra-flag":     func(b *Block) { b.Body[2][0] = ir.SetFlag{Flag: ir.V} },
		"extra-store":    func(b *Block) { b.Body[1] = b.Body[0] },
		"inverted":       func(b *Block) { b.Body[6][0] = ir.CondBranch{Flag: ir.ZF, TakeIf: 1} },
		"wrap":           func(b *Block) { b.Body[5] = highCompare(x, 65535, 2); b.Body[6][0] = ir.CondBranch{Flag: ir.C} },
		"unsized-latch":  func(b *Block) { b.Body[5] = highCompare(x, 120, 1) },
	} {
		b := loop()
		mutate(&b)
		if p := run(b); p != nil {
			t.Errorf("%s: accepted unsafe fill %+v", name, p.Fill)
		}
	}
}
