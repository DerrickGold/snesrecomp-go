package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"strings"
	"testing"
)

func projectionFixture() []instructionIR {
	var instructions []instructionIR
	for i, width := range []int{1, 2, 2, 2} {
		v := ir.Value{ID: i + 1}
		instructions = append(instructions, instructionIR{
			decoded: &decoder.DecodedInstruction{Instruction: &cpu65816.Instruction{}},
			ops:     []ir.Op{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x6000}, Width: width, Src: v}},
		})
	}
	return instructions
}

func TestProjectionTransactionSafety(t *testing.T) {
	if _, count := projectionTransaction(projectionFixture()); count != 4 {
		t.Fatalf("matched %d instructions", count)
	}
	for name, barrier := range map[string]ir.Op{
		"mmio":               ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x4210}, Width: 1},
		"change data bank":   ir.WriteReg{Reg: ir.DB},
		"change direct page": ir.WriteReg{Reg: ir.D},
		"change index":       ir.IncReg{Reg: ir.X, Delta: 1},
		"unknown":            ir.Call{},
		"wide direct offset": ir.Read{Seg: ir.SegRef{Kind: ir.Direct, Offset: 0x2000}, Width: 2},
		"read observer":      ir.Read{Seg: ir.SegRef{Kind: ir.Direct, Offset: 0x10}, Width: 1, SitePC: 0x808000},
	} {
		t.Run(name, func(t *testing.T) {
			instructions := projectionFixture()
			instructions[1].ops = append([]ir.Op{barrier}, instructions[1].ops...)
			if _, count := projectionTransaction(instructions); count != 0 {
				t.Fatal("unsafe transaction accepted")
			}
		})
	}
	for _, index := range []int{0, 1, 2, 3} {
		instructions := projectionFixture()
		instructions[index].decoded.Instruction.DispatchOpen = true
		if _, count := projectionTransaction(instructions); count != 0 {
			t.Fatal("crossed dispatch boundary")
		}
	}
	if _, count := projectionTransaction(projectionFixture()[:3]); count != 0 {
		t.Fatal("incomplete transaction accepted")
	}
	instructions := projectionFixture()
	instructions[2].ops[1] = ir.Write{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x6000}, Width: 1}
	if _, count := projectionTransaction(instructions); count != 0 {
		t.Fatal("wrong width accepted")
	}
	y := ir.Y
	if ir.ProjectionPayloadSafe(ir.Read{Seg: ir.SegRef{Kind: ir.Direct, Index: &y}, Width: 1}) {
		t.Fatal("unguarded index accepted")
	}
}

func TestProjectionLoweringBeforePackedEmission(t *testing.T) {
	// SEP/LDA/STA command, REP, then three DP input loads and data writes.
	data := []byte{0xe2, 0x20, 0xa9, 6, 0x8d, 0, 0x60, 0xc2, 0x20,
		0xa5, 0x10, 0x8d, 0, 0x60, 0xa5, 0x12, 0x8d, 0, 0x60, 0xa5, 0x14, 0x8d, 0, 0x60,
		0xad, 0, 0x70, 0x60}
	for _, packed := range []bool{false, true} {
		context := codegen.NewContext()
		context.DSP1ProjectionIR = true
		context.TuneCompactIR = true
		context.Compact = codegen.NewCompactCatalog()
		if packed {
			context.Compact = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{0x8100: {}})
		}
		source := emitTestFunction(t, data, FunctionOptions{Name: "Projection", Codegen: context})
		_, support := context.Compact.Sources(nil)
		for _, want := range []string{"sr_dsp1_project06_begin(", "sr_dsp1_project06_submit(", "sr_dsp1_project06_read("} {
			if !strings.Contains(source+support, want) {
				t.Fatalf("packed=%v missing %s", packed, want)
			}
		}
		if packed && !strings.Contains(source, "sr_compact_run_block(") {
			t.Fatal("transaction escaped packed emission")
		}
	}
}
