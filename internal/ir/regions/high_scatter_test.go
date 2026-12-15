package regions

import (
	"reflect"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// A variable length list of word records. An optional transform changes
// a field, an external edge rejects oversized results, and accepted records
// update two arrays with different cursors and overlapping word writes.
func scatterFixture() *Unit {
	x, y := ir.X, ir.Y
	page := ir.SegRef{Kind: ir.Direct, Offset: 0x13}
	row := ir.SegRef{Kind: ir.AbsoluteBank, Index: &y}
	dst := ir.SegRef{Kind: ir.AbsoluteBank, Index: &x, Offset: 0x220}
	aux := ir.SegRef{Kind: ir.AbsoluteBank, Index: &x, Offset: 0x440}
	slot := ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x610}
	v := ir.Value{ID: 1}
	wide := uint8(0)
	load := func(src ir.SegRef, r ir.Reg) []ir.Op {
		return []ir.Op{ir.Read{Seg: src, Width: 2, Out: v}, ir.WriteReg{Reg: r, Src: v}, ir.SetNZ{Src: v, Width: 2}}
	}
	store := func(target ir.SegRef) []ir.Op {
		return []ir.Op{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: target, Width: 2, Src: v}}
	}
	first, modify, filter := block(0x9000), block(0x9010), block(0x9020)
	emit, back := block(0x9030), block(0x9080)
	first.Body = [][]ir.Op{load(row, ir.A), store(page), {ir.CondBranch{Flag: ir.ZF, TakeIf: 1}}}
	modify.Body = [][]ir.Op{{ir.IncMem{Seg: page, Width: 2, Delta: 1}}}
	filter.Body = [][]ir.Op{load(page, ir.A), highCompare(ir.A, 0x4000, 2), {ir.CondBranch{Flag: ir.C, TakeIf: 1}}}
	emit.Body = [][]ir.Op{
		store(dst),
		{ir.PushReg{Reg: x, StaticX: &wide}},
		load(slot, x),
		store(aux),
		{ir.PullReg{Reg: x, StaticX: &wide}},
		{ir.IncReg{Reg: x, Delta: 1}},
		store(dst),
		{ir.IncReg{Reg: x, Delta: 2}},
		{ir.IncMem{Seg: slot, Width: 2, Delta: 1}},
		{ir.Transfer{Source: y, Destination: ir.A}},
		{ir.SetFlag{Flag: ir.C, Value: 0}},
		highALU(ir.Add, 8),
		{ir.Transfer{Source: ir.A, Destination: y}},
		load(row, ir.A),
		highCompare(ir.A, 0x1234, 2),
		{ir.CondBranch{Flag: ir.ZF, TakeIf: 1}},
	}
	back.Body = [][]ir.Op{{ir.Goto{}}}
	u := unit(first, modify, filter, emit, back, ret(0x9088, false))
	link(u, 0, 1, ir.FlowNext)
	link(u, 0, 2, ir.FlowTaken)
	link(u, 1, 2, ir.FlowNext)
	link(u, 2, 3, ir.FlowNext)
	u.Blocks[2].Exit.Edges = append(u.Blocks[2].Exit.Edges, ir.FlowEdge{Kind: ir.FlowTaken, Target: -1, PC: 0x9900})
	link(u, 3, 4, ir.FlowNext)
	link(u, 3, 5, ir.FlowTaken)
	link(u, 4, 0, ir.FlowJump)
	return u
}

func TestScatterRecordLayout(t *testing.T) {
	p := discover(t, scatterFixture()).Lift()
	s := p.Scatter(0)
	if s == nil || s.Header != 0 || s.Exit != 5 || s.InputStride != 8 || s.OutputStride != 3 || s.InputBytes != 10 || s.Sentinel != 0x1234 || len(s.Bail) != 1 {
		t.Fatalf("%+v", s)
	}
	if s.MaxD != 0x220-0x15 || s.MaxX != 0x440-0x223 || s.MaxSlot != 0x610-0x442 || s.MinS != 0x613 {
		t.Fatal(s)
	}
	if len(s.Writes) != 7 || s.Writes[0].Guard == s.Writes[1].Guard || s.Writes[2].Offset != 0x220 || s.Writes[3].Base != "stack" || s.Writes[4].Base != "slot" || s.Writes[5].Offset != 0x221 || s.Writes[6].Base != "counter" {
		t.Fatal(s.Writes)
	}
	if v := s.Values[s.Writes[2].Value]; v.Op != "select" {
		t.Fatal("lost conditional field forwarding", v)
	}
	if !reflect.DeepEqual(p.Scatter(0), s) {
		t.Fatal("unstable plan")
	}
}

func TestScatterProofRejects(t *testing.T) {
	for name, edit := range map[string]func(*Unit){
		"unbalanced stack":   func(u *Unit) { u.Blocks[3].Body[4][0] = ir.Nop{} },
		"wrong counter step": func(u *Unit) { op := u.Blocks[3].Body[8][0].(ir.IncMem); op.Delta = -1; u.Blocks[3].Body[8][0] = op },
		"source mutation":    func(u *Unit) { u.Blocks[1].Body[0][0] = ir.IncReg{Reg: ir.Y, Delta: 1} },
		"source overlap":     func(u *Unit) { op := u.Blocks[1].Body[0][0].(ir.IncMem); op.Seg.Offset++; u.Blocks[1].Body[0][0] = op },
		"output aliases secondary": func(u *Unit) {
			op := u.Blocks[3].Body[0][1].(ir.Write)
			op.Seg.Offset = 0x43f
			u.Blocks[3].Body[0][1] = op
		},
		"read observer":         func(u *Unit) { op := u.Blocks[0].Body[0][0].(ir.Read); op.SitePC = 2; u.Blocks[0].Body[0][0] = op },
		"unknown carry":         func(u *Unit) { u.Blocks[3].Body[10][0] = ir.Nop{} },
		"missing status shadow": func(u *Unit) { u.Blocks[3].Body[13] = u.Blocks[3].Body[13][:2] },
		"status barrier":        func(u *Unit) { u.Blocks[1].StateBarrier = true },
		"internal cycle": func(u *Unit) {
			link(u, 1, 1, ir.FlowTaken)
			u.Blocks[1].Body = append(u.Blocks[1].Body, []ir.Op{ir.CondBranch{Flag: ir.ZF}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			u := scatterFixture()
			edit(u)
			p := discover(t, u).Lift()
			for i := range p.Loops {
				if s := p.Scatter(i); s != nil {
					t.Fatalf("admitted %+v", s)
				}
			}
		})
	}
}
