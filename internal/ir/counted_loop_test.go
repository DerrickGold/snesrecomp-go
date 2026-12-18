package ir_test

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Exercise the decoded, lowered and optionally composed forms of a
// constant fill. The address step and the countdown can differ.
func accumulatorFill(t *testing.T, m, x uint8, tune bool) ir.RoutineFlow {
	t.Helper()
	var body [][]ir.Op
	for _, opcode := range []byte{0x9e, 0xe8, 0xe8, 0x3a, 0x3a, 0x10} {
		if opcode == 0xe8 && m == 1 && len(body) == 2 {
			continue
		}
		body = append(body, decodeCase(t, opcode, 0x8b, m, x, 0).ops)
	}
	if tune {
		tuned := ir.TuneBlock(body)
		body = nil
		for _, ins := range tuned {
			body = append(body, ins.Ops)
		}
	}
	return ir.RoutineFlow{ComposedScalars: tune, Blocks: []ir.FlowBlock{
		{PC: 10, M: m, X: x, Instructions: body, Exit: ir.FlowExit{Edges: []ir.FlowEdge{
			{Kind: ir.FlowNext, PC: 20, Target: 1, M: m, X: x},
			{Kind: ir.FlowTaken, PC: 10, Target: 0, M: m, X: x},
		}}},
		{PC: 20, M: m, X: x},
	}}
}

func TestCountedAccumulatorFillProof(t *testing.T) {
	for mx := uint8(0); mx < 4; mx++ {
		for _, tune := range []bool{false, true} {
			f := accumulatorFill(t, mx>>1, mx&1, tune)
			p := f.CountedLoopAt(0)
			if p == nil || p.Counter != ir.A || p.Delta != -2 || !p.Negative || p.Step != 2 ||
				p.Fill == nil || p.Fill.Byte != 0 || p.Fill.FromA || p.Fill.Width != 2-int(mx>>1) ||
				p.Stride[ir.X] != p.Fill.Width || !p.Memory.CheckDB || len(p.Memory.Guards) != 1 ||
				!p.State.Inputs.Has(ir.A) || !p.State.Inputs.Has(ir.X) || !p.State.Commit[0].After.Has(ir.A) {
				t.Fatalf("mx=%d tuned=%v plan=%+v", mx, tune, p)
			}
			if q := f.CountedLoopAt(0); q == nil || q.Delta != p.Delta || q.Stride[ir.X] != p.Stride[ir.X] {
				t.Fatal("planning altered the fallback body")
			}
		}
	}
}

func TestCountedAccumulatorFillRejects(t *testing.T) {
	for _, bad := range []struct {
		name    string
		at      int
		opcode  byte
		operand uint32
	}{
		{"varying store", 0, 0x9d, 0x200}, // STA abs,X
		{"MMIO", 0, 0x9e, 0x2100},
		{"index gap", 1, 0xc8, 0}, // INY
		{"carry", 2, 0x38, 0},     // SEC
		{"SBC", 3, 0xe9, 1},
		{"other counter", 3, 0x88, 0}, // DEY
		{"cancelling", 3, 0x1a, 0},    // INC A
		{"BMI", 5, 0x30, 0},
		{"BNE", 5, 0xd0, 0},
	} {
		t.Run(bad.name, func(t *testing.T) {
			f := accumulatorFill(t, 0, 0, false)
			f.Blocks[0].Instructions[bad.at] = decodeCase(t, bad.opcode, bad.operand, 0, 0, 0).ops
			if p := f.CountedLoopAt(0); p != nil {
				t.Fatalf("unsupported loop accepted: %+v", p)
			}
		})
	}
}
