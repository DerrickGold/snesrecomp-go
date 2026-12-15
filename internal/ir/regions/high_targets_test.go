package regions

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func pushedImmediate(kind ir.AluKind, k byte) []ir.Op {
	lhs, rhs, out := ir.Value{ID: 2}, ir.Value{ID: 1}, ir.Value{ID: 3}
	return []ir.Op{
		ir.ConstI{Value: uint32(k), Width: 1, Out: rhs},
		ir.ReadReg{Reg: ir.A, Out: lhs},
		ir.Alu{Kind: kind, LHS: lhs, RHS: rhs, Width: 1, Out: &out},
		ir.WriteReg{Reg: ir.A, Src: out},
	}
}

func pushedFixture(ops [][]ir.Op, high byte, lows ...byte) *Program {
	site := ir.HandlerKey{Address: 0x9c2400, M: 1}
	value := ir.Value{ID: 1}
	n := Node{
		Start: site, Last: site, Return: "rts", PDepth: 1, PStack: 2,
		Body: append(ops,
			[]ir.Op{ir.ReadReg{Reg: ir.A, Out: value}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Offset: 0x27}, Width: 1, Src: value}},
			[]ir.Op{ir.PushEffectiveAddress{Seg: ir.SegRef{Kind: ir.DPIndirect, Offset: 0x27}}},
			[]ir.Op{ir.Return{}}),
	}
	p := &Program{graph: &Graph{Nodes: []Node{n}}, Functions: map[int]*Function{0: {Entry: 0}}}
	for _, low := range lows {
		address := 0x9c0000 | uint32(uint16(high)<<8+uint16(low)+1)
		id := len(p.graph.Nodes)
		key := ir.HandlerKey{Address: address, M: 1}
		p.graph.Nodes = append(p.graph.Nodes, Node{Owner: id, Start: key, Last: key, PDepth: 1, PStack: 2})
		p.Functions[id] = &Function{Entry: id}
	}
	return p
}

func TestPushedTable(t *testing.T) {
	a, b := ir.Value{ID: 1}, ir.Value{ID: 2}
	for _, test := range []struct {
		name string
		ops  [][]ir.Op
		high byte
		lows []byte
	}{
		{"plain", [][]ir.Op{pushedImmediate(ir.And, 5)}, 0x43, []byte{0, 1, 4, 5}},
		{"shift then add", [][]ir.Op{
			pushedImmediate(ir.And, 3),
			{ir.ReadReg{Reg: ir.A, Out: a}, ir.Shift{Kind: ir.ASL, Width: 1, Src: a, Out: b}, ir.WriteReg{Reg: ir.A, Src: b}},
			pushedImmediate(ir.Add, 0x35),
		}, 0x81, []byte{0x35, 0x37, 0x39, 0x3b}},
		{"fused shift", [][]ir.Op{
			pushedImmediate(ir.And, 0x30), {ir.ShiftRun{Kind: ir.LSR, Width: 1, WriteWidth: 1, Count: 3}},
		}, 0x17, []byte{0, 2, 4, 6}},
		{"carry from masked input", [][]ir.Op{
			pushedImmediate(ir.And, 0x81), {ir.ShiftRun{Kind: ir.ASL, Width: 1, Count: 1}}, pushedImmediate(ir.Add, 0),
		}, 0x32, []byte{0, 1, 2, 3}},
		{"near return wraps without changing bank", [][]ir.Op{
			pushedImmediate(ir.And, 3), {ir.SetFlag{Flag: ir.C, Value: 1}}, pushedImmediate(ir.Add, 0xfc),
		}, 0xff, []byte{0xfd, 0xfe, 0xff, 0}},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := pushedFixture(test.ops, test.high, test.lows...)
			table := p.PushedTable(0)
			if table == nil || table.High != test.high || table.Slot != 0x27 || len(table.Targets) != len(test.lows) {
				t.Fatalf("table = %+v", table)
			}
			for i, low := range test.lows {
				if table.Targets[low] != i+1 {
					t.Fatalf("target %x = %d", low, table.Targets[low])
				}
			}
		})
	}
}

func TestPushedTableRejectsIncompleteEvidence(t *testing.T) {
	tests := map[string]func(*Program){
		"wrong width":     func(p *Program) { p.graph.Nodes[0].Last.M = 0 },
		"external":        func(p *Program) { p.graph.Nodes[0].External = []ir.FlowEdge{{}} },
		"hook":            func(p *Program) { p.graph.Nodes[2].Boundary = "hook" },
		"target width":    func(p *Program) { p.graph.Nodes[2].Start.X = 1 },
		"other bank":      func(p *Program) { p.graph.Nodes[2].Start.Address ^= 1 << 16 },
		"borrowed status": func(p *Program) { p.graph.Nodes[2].PStack = 0 },
		"missing entry":   func(p *Program) { delete(p.Functions, 1) },
		"long return":     func(p *Program) { p.graph.Nodes[0].Body[3][0] = ir.Return{Long: true} },
		"wrong slot": func(p *Program) {
			p.graph.Nodes[0].Body[2][0] = ir.PushEffectiveAddress{Seg: ir.SegRef{Kind: ir.DPIndirect, Offset: 0x28}}
		},
		"dead value": func(p *Program) { p.graph.Nodes[0].Body[1][0] = ir.ReadReg{Reg: ir.A, Out: ir.Value{ID: 44}} },
		"unknown carry": func(p *Program) {
			n := &p.graph.Nodes[0]
			n.Body = append([][]ir.Op{n.Body[0], pushedImmediate(ir.Add, 0)}, n.Body[1:]...)
		},
		"ambiguous high": func(p *Program) {
			for i := 1; i <= 4; i++ {
				target := p.graph.Nodes[i]
				target.Start.Address += 0x100
				target.Owner = i + 4
				p.graph.Nodes = append(p.graph.Nodes, target)
				p.Functions[i+4] = &Function{Entry: i + 4}
			}
		},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			p := pushedFixture([][]ir.Op{pushedImmediate(ir.And, 3)}, 0x81, 0, 1, 2, 3)
			change(p)
			if table := p.PushedTable(0); table != nil {
				t.Fatalf("unsafe table %+v", table)
			}
		})
	}
}
