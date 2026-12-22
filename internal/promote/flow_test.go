package promote

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// flowUnit builds blocks at sixteen bits. The last one returns.
type flowBlock struct {
	next []int
	code [][]ir.Op
}

func flowFacts(t *testing.T, blocks ...flowBlock) []facts {
	t.Helper()
	pc := func(i int) uint32 { return 0x8000 + uint32(i)*0x40 }
	u := &Unit{Key: ir.HandlerKey{Address: pc(0)}, Name: "f", Reset: true, Vector: true}
	for i, f := range append(blocks, flowBlock{code: [][]ir.Op{{ir.Return{}}}}) {
		b := Block{PC: pc(i), Origin: i, Lead: pc(i)}
		for j, ops := range f.code {
			b.Code = append(b.Code, Instr{PC: pc(i) + uint32(j)*2, Ops: ops})
		}
		for _, to := range f.next {
			b.Next = append(b.Next, Edge{Target: to, PC: pc(to)})
		}
		u.Blocks = append(u.Blocks, b)
	}
	return Plan([]*Unit{u}, func(b byte) byte { return b }).order[0].in
}

// Diamonds and loops, as the planner sees them.
func TestFlowJoinsAndRefinesX(t *testing.T) {
	a, b, x := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.X
	ldx := func(v uint32) []ir.Op {
		return []ir.Op{ir.ConstI{Value: v, Width: 2, Out: a}, ir.WriteReg{Reg: x, Src: a}, ir.SetNZ{Src: a, Width: 2}}
	}
	unknown := []ir.Op{ir.Read{Seg: ir.SegRef{Kind: ir.Direct, Offset: 4}, Width: 2, Out: a}, ir.WriteReg{Reg: x, Src: a}, ir.SetNZ{Src: a, Width: 2}}
	cpx := func(v uint32) []ir.Op {
		return []ir.Op{ir.ConstI{Value: v, Width: 2, Out: a}, ir.ReadReg{Reg: x, Out: b}, ir.Alu{Kind: ir.Compare, LHS: b, RHS: a, Width: 2}}
	}
	step := func(delta int) []ir.Op { return []ir.Op{ir.IncReg{Reg: x, Delta: delta}} }
	branch := func(flag ir.Reg, takeIf int) []ir.Op { return []ir.Op{ir.CondBranch{Flag: flag, TakeIf: takeIf}} }
	jump := []ir.Op{ir.Goto{}}
	diamond := func(left, right []ir.Op) []flowBlock {
		return []flowBlock{{[]int{1, 2}, [][]ir.Op{branch(ir.V, 1)}}, {[]int{3}, [][]ir.Op{left, jump}}, {[]int{3}, [][]ir.Op{right, jump}}}
	}
	for _, c := range []struct {
		name     string
		blocks   []flowBlock
		at       int
		min, max uint32
	}{
		{"different constants", diamond(ldx(3), ldx(9)), 3, 3, 9},
		{"unknown on one side", diamond(ldx(3), unknown), 3, 0, 0xffff},
		{"below, fall through", []flowBlock{{[]int{1, 2}, [][]ir.Op{unknown, cpx(9), branch(ir.C, 1)}}, {[]int{2}, [][]ir.Op{jump}}}, 1, 0, 8},
		{"not below, taken", []flowBlock{{[]int{2, 1}, [][]ir.Op{unknown, cpx(9), branch(ir.C, 1)}}, {[]int{2}, [][]ir.Op{jump}}}, 1, 9, 0xffff},
		{"equal, taken", []flowBlock{{[]int{2, 1}, [][]ir.Op{unknown, cpx(9), branch(ir.ZF, 1)}}, {[]int{2}, [][]ir.Op{jump}}}, 1, 9, 9},
		{"CLC in between", []flowBlock{{[]int{1, 2}, [][]ir.Op{unknown, cpx(9), {ir.SetFlag{Flag: ir.C}}, branch(ir.C, 1)}}, {[]int{2}, [][]ir.Op{jump}}}, 1, 0, 0xffff},
		{"DEX BPL", []flowBlock{{[]int{1}, [][]ir.Op{ldx(7), jump}}, {[]int{2, 1}, [][]ir.Op{step(-1), branch(ir.N, 0)}}}, 1, 0, 7},
		{"INX CPX BCC", []flowBlock{{[]int{1}, [][]ir.Op{ldx(0), jump}}, {[]int{2, 1}, [][]ir.Op{step(1), cpx(20), branch(ir.C, 0)}}}, 1, 0, 19},
		{"too many trips to follow", []flowBlock{{[]int{1}, [][]ir.Op{ldx(0), jump}}, {[]int{2, 1}, [][]ir.Op{step(1), cpx(500), branch(ir.C, 0)}}}, 1, 0, 0xffff},
		{"INX without an end", []flowBlock{{[]int{1}, [][]ir.Op{ldx(1), jump}}, {[]int{2, 1}, [][]ir.Op{step(1), branch(ir.V, 0)}}}, 1, 0, 0xffff},
	} {
		if got := flowFacts(t, c.blocks...)[c.at].x; got.Min != c.min || got.Max != c.max {
			t.Errorf("%s: X is %+v, want %x to %x", c.name, got, c.min, c.max)
		}
	}
}

// The trace and the planner merge the bases by the same rule. Which path had
// which fact makes no difference.
func TestBaseJoins(t *testing.T) {
	bases := []base{{}, {kind: baseLow}, {baseConst, 0}, {baseConst, 0x7e}, {baseConst, 0x81}, {baseConst, 0x1e01}}
	for _, p := range bases {
		for _, q := range bases {
			f, g := facts{seen: true, db: p, d: p}, facts{seen: true, db: q, d: q}
			f.push(exactly(0x1234), 2)
			g.push(exactly(0x1234), 2)
			fg, gf := f, g
			fg.joinBases(&g)
			gf.joinBases(&f)
			if fg.db != gf.db || fg.d != gf.d || !p.implies(fg.db, lowBank) && fg.db.kind != baseAny || !q.implies(fg.d, lowPage) && fg.d.kind != baseAny {
				t.Errorf("%+v and %+v gave %+v %+v and %+v %+v", p, q, fg.db, fg.d, gf.db, gf.d)
			}
			if v, ok := fg.pushed.Constant(2); !ok || v != 0x1234 {
				t.Errorf("lost the pushed word: %+v", fg.pushed)
			}
			g.push(exactly(1), 1)
			if g.joinBases(&f); len(g.pushed) != 0 {
				t.Errorf("paired different stacks: %+v", g.pushed)
			}
		}
	}
}

// A comparison belongs to the path it is on. Where two paths meet in front
// of a branch, neither their different comparisons nor one path without any
// says anything about X behind it, even if all else they know is the same.
func TestComparisonEndsAtAJoin(t *testing.T) {
	a, b, x := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.X
	cpx := func(v uint32) []ir.Op {
		return []ir.Op{ir.ConstI{Value: v, Width: 2, Out: a}, ir.ReadReg{Reg: x, Out: b}, ir.Alu{Kind: ir.Compare, LHS: b, RHS: a, Width: 2}}
	}
	branch := func(flag ir.Reg) []ir.Op { return []ir.Op{ir.CondBranch{Flag: flag, TakeIf: 1}} }
	jump := []ir.Op{ir.Goto{}}
	for _, arms := range [][2][]ir.Op{{cpx(5), cpx(7)}, {cpx(7), cpx(5)}, {cpx(5), {ir.Nop{}}}, {{ir.Nop{}}, cpx(5)}} {
		in := flowFacts(t,
			flowBlock{[]int{1, 2}, [][]ir.Op{branch(ir.V)}},
			flowBlock{[]int{3}, [][]ir.Op{arms[0], jump}},
			flowBlock{[]int{3}, [][]ir.Op{arms[1], jump}},
			flowBlock{[]int{4, 5}, [][]ir.Op{branch(ir.C)}},
			flowBlock{[]int{5}, [][]ir.Op{jump}})
		// X is 5 or 6 on the first pair's second path, and anything on a
		// path that never compared it.
		for _, at := range []int{4, 5} {
			if got := in[at].x; got.Min != 0 || got.Max != 0xffff {
				t.Errorf("%v: block %d took X for %+v", arms, at, got)
			}
		}
	}
	// With one way in, the comparison is still good in the next block.
	in := flowFacts(t,
		flowBlock{[]int{1}, [][]ir.Op{cpx(5), jump}},
		flowBlock{[]int{2, 3}, [][]ir.Op{branch(ir.C)}},
		flowBlock{[]int{3}, [][]ir.Op{jump}})
	if got := in[2].x; got.Max != 4 {
		t.Errorf("lost a comparison along a single edge: %+v", got)
	}
}
