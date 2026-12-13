package emitter

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestCompactNativeShortRunsLeaveSingleInstructionsNative(t *testing.T) {
	catalog := codegen.NewCompactCatalog()
	decoded := &decoder.DecodedInstruction{Instruction: &cpu65816.Instruction{}}
	nop := instructionIR{decoded: decoded, ops: []ir.Op{ir.Nop{}}}
	pc := uint32(0x808000)
	if _, count := compactRun(catalog, []instructionIR{nop}, &pc); count != 1 {
		t.Fatalf("ordinary packed profile emitted %d instructions", count)
	}
	catalog.NativeShortRuns = true
	if _, count := compactRun(catalog, []instructionIR{nop}, &pc); count != 0 {
		t.Fatalf("native short runs packed %d instructions", count)
	}
	if _, count := compactRun(catalog, []instructionIR{nop, nop}, &pc); count != 2 {
		t.Fatalf("native short runs failed to pack a two-instruction run, got %d", count)
	}
}

func TestRegisterTuningPreservesDispatchBoundaries(t *testing.T) {
	plain := &decoder.DecodedInstruction{Instruction: &cpu65816.Instruction{}}
	barrier := &decoder.DecodedInstruction{Instruction: &cpu65816.Instruction{DispatchOpen: true}}
	increment := []ir.Op{ir.IncReg{Reg: ir.X, Delta: 1}}
	instructions := []instructionIR{
		{decoded: plain, ops: increment}, {decoded: plain, ops: increment},
		{decoded: barrier, ops: increment},
		{decoded: plain, ops: increment}, {decoded: plain, ops: increment},
	}
	result := tuneCompactBlock(instructions, false)
	if len(result) != 3 || result[1].decoded != barrier {
		t.Fatal("fusion crossed a dispatch boundary")
	}
	for i, delta := range []int{2, 1, 2} {
		op, ok := result[i].ops[0].(ir.IncReg)
		if !ok || op.Delta != delta {
			t.Fatalf("result %d has unexpected fused operation %#v", i, result[i].ops)
		}
	}
}

func TestTunedCallsConsumeComposedProofs(t *testing.T) {
	target := uint32(0x008400)
	plain := &decoder.DecodedInstruction{Instruction: &cpu65816.Instruction{}}
	head := &decoder.DecodedInstruction{Instruction: &cpu65816.Instruction{}}
	makeStep := func(op ir.Op) instructionIR { return instructionIR{decoded: plain, ops: []ir.Op{op}} }
	pre := []instructionIR{
		makeStep(ir.RepFlags{Mask: 0x30}),
		{decoded: head, ops: []ir.Op{ir.IncReg{Reg: ir.Y, Delta: 4}}},
		makeStep(ir.IncReg{Reg: ir.Y, Delta: 1}),
		makeStep(ir.ShiftRun{Kind: ir.ASL, Width: 2, Count: 2}),
		makeStep(ir.Transfer{Source: ir.A, Destination: ir.X}),
	}
	call := makeStep(ir.Call{Target: &target})
	seq := append(pre, call)
	for _, prove := range []bool{true, false} {
		got := tuneCompactBlock(seq, prove)
		if len(got) != 5 || got[1].decoded != head || got[1].ops[0].(ir.IncReg).Delta != 5 ||
			got[2].ops[0].(ir.ShiftRun).WriteWidth != 2 || got[4].ops[0].(ir.Call).ProvenMX != prove {
			t.Fatalf("call proof enabled=%v: %v", prove, got)
		}
	}
	if call.ops[0].(ir.Call).ProvenMX || pre[3].ops[0].(ir.ShiftRun).WriteWidth != 0 {
		t.Fatal("modified shared input")
	}
	for _, fence := range []instructionIR{
		makeStep(ir.Read{Width: 1}), makeStep(ir.DSP1Projection{}), makeStep(ir.PullReg{Reg: ir.P}),
		{decoded: &decoder.DecodedInstruction{Instruction: &cpu65816.Instruction{DispatchOpen: true}}, ops: []ir.Op{ir.Nop{}}},
	} {
		input := append(append([]instructionIR{}, pre...), fence, call)
		got := tuneCompactBlock(input, true)
		if got[len(got)-1].ops[0].(ir.Call).ProvenMX {
			t.Fatalf("retained call proof past %T", fence.ops[0])
		}
	}
}
