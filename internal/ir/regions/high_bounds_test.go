package regions

import (
	"maps"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func highALU(kind ir.AluKind, c uint32) []ir.Op {
	ops := highCompare(ir.A, c, 2)
	v := ir.Value{ID: 3}
	a := ops[2].(ir.Alu)
	a.Kind, a.Out = kind, &v
	ops[2] = a
	return append(ops, ir.WriteReg{Reg: ir.A, Src: v})
}

func highLoad() []ir.Op {
	x, bank, v := ir.X, byte(8), ir.Value{ID: 1}
	return []ir.Op{
		ir.Read{Seg: ir.SegRef{Kind: ir.Long, Bank: &bank, Offset: 0xb000, Index: &x}, Width: 2, Out: v},
		ir.WriteReg{Reg: ir.A, Src: v},
		ir.SetNZ{Src: v, Width: 2},
	}
}

func TestIndexBoundsTableAndComplement(t *testing.T) {
	// Compute a table index under a range check, then derive another
	// index as (uint16)(~(value & 255) + 255 + C).
	for _, takeIf := range []int{0, 1} {
		a, b := block(0x8100), ret(0x8180, false)
		a.Body = [][]ir.Op{{ir.RepFlags{Mask: 0x30}}, highCompare(ir.A, 570, 2), {ir.CondBranch{Flag: ir.C, TakeIf: takeIf}}}
		b.Body = [][]ir.Op{
			{ir.Transfer{Source: ir.A, Destination: ir.X}},
			highLoad(),
			highALU(ir.And, 255),
			highALU(ir.Xor, 65535),
			{ir.SetFlag{Flag: ir.C, Value: 1}},
			highALU(ir.Add, 255),
			{ir.Transfer{Source: ir.A, Destination: ir.X}},
			highLoad(),
			{ir.SepFlags{Mask: 0x10}},
			highLoad(),
		}
		u := unit(a, ret(0x8110, false), b)
		link(u, 0, 1+takeIf, ir.FlowNext)
		link(u, 0, 2-takeIf, ir.FlowTaken)
		g := discover(t, u)
		bounds := func(entry int) map[[2]int]uint32 {
			p := g.Lift()
			return p.IndexBounds(p.Functions[0].Members, entry)
		}
		if m := bounds(0); !maps.Equal(m, map[[2]int]uint32{{2, 1}: 569, {2, 7}: 255}) {
			t.Fatal(m)
		}
		// Starting immediately at the lookup bypasses the compare.
		if m := bounds(2); !maps.Equal(m, map[[2]int]uint32{{2, 7}: 255}) {
			t.Fatal(m)
		}
		// With C unknown, the result straddles a 16-bit wrap.
		g.Nodes[2].Body[4][0] = ir.Nop{}
		if m := bounds(0); !maps.Equal(m, map[[2]int]uint32{{2, 1}: 569}) {
			t.Fatal(m)
		}
		// A byte comparison never bounds the entire accumulator.
		g.Nodes[0].Body[1] = highCompare(ir.A, 35, 1)
		if m := bounds(0); len(m) != 0 {
			t.Fatal(m)
		}
	}
}

func TestIndexBoundsWideningAndBarrier(t *testing.T) {
	a, b, c := block(0x8000), block(0x8010), block(0x8020)
	a.Body = [][]ir.Op{highALU(ir.And, 0xff), {ir.Transfer{Source: ir.A, Destination: ir.X}}}
	b.Body = [][]ir.Op{highLoad(), {ir.CondBranch{Flag: ir.N}}}
	c.Body = [][]ir.Op{{ir.IncReg{Reg: ir.X, Delta: -1}}}
	u := unit(a, b, c, ret(0x8030, false))
	link(u, 0, 1, ir.FlowNext)
	link(u, 1, 2, ir.FlowNext)
	link(u, 1, 3, ir.FlowTaken)
	link(u, 2, 1, ir.FlowNext)
	g := discover(t, u)
	bounds := func() map[[2]int]uint32 {
		p := g.Lift()
		return p.IndexBounds(p.Functions[0].Members, 0)
	}
	// Every input on the first iteration is small. One later iteration
	// can wrap zero to 65535. A first-visit report would be unsound.
	if m := bounds(); len(m) != 0 {
		t.Fatal(m)
	}
	g.Nodes[2].Body[0][0] = ir.Nop{}
	if m := bounds(); !maps.Equal(m, map[[2]int]uint32{{1, 0}: 255}) {
		t.Fatal(m)
	}
	g.Nodes[2].StateBarrier = true
	if m := bounds(); len(m) != 0 {
		t.Fatal(m)
	}
}

func TestIndexBoundsCallsAndNarrowWrites(t *testing.T) {
	b := call(0x8100, 0x9000, false)
	b.Body = [][]ir.Op{
		highALU(ir.And, 0xff),
		{ir.Transfer{Source: ir.A, Destination: ir.X}},
		highLoad(),
	}
	r := ret(0x8103, false)
	r.Body = [][]ir.Op{highLoad()}
	a := unit(b, r)
	link(a, 0, 1, ir.FlowResume)
	g := discover(t, a, unit(ret(0x9000, false)))
	bounds := func() map[[2]int]uint32 {
		p := g.Lift()
		return p.IndexBounds(p.Functions[0].Members, 0)
	}
	if m := bounds(); !maps.Equal(m, map[[2]int]uint32{{0, 2}: 255}) {
		t.Fatal(m)
	}
	// A narrow write to A preserves an unknown B. TAX copies the full word.
	g.Nodes[0].Body[0][3] = ir.WriteReg{Reg: ir.A, Src: ir.Value{ID: 3}, Width: 1}
	if m := bounds(); len(m) != 0 {
		t.Fatal(m)
	}
}
