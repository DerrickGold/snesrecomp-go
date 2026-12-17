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

func TestProjectionReadBanksBeforePackedEmission(t *testing.T) {
	// Byte, word and mirrored long reads must keep their literal banks.
	// The absolute read still uses DB even in the same instruction run.
	data := []byte{
		0xaf, 0, 0x70, 0, 0xc2, 0x20,
		0xaf, 0, 0x70, 0x80, 0xaf, 0, 0x60, 0x9f, 0xad, 0, 0x60,
		// Outside the DSP-1 bank range, wrong offset, indexed.
		0xaf, 0, 0x70, 0x20, 0xaf, 1, 0x60, 0x9f, 0xbf, 0, 0x70, 0, 0x60,
	}
	for _, packed := range []bool{false, true} {
		for _, enabled := range []bool{false, true} {
			context := codegen.NewContext()
			context.DSP1ProjectionIR = enabled
			context.TuneCompactIR = true
			context.ComposeCompactIR = true
			context.Compact = codegen.NewCompactCatalog()
			if packed {
				context.Compact = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{0x8100: {}})
			}
			source := emitTestFunction(t, data, FunctionOptions{Name: "ProjectionReads", Codegen: context})
			_, support := context.Compact.Sources(nil)
			if packed && !strings.Contains(source, "sr_compact_run_block(") {
				t.Fatal("projection reads escaped packed emission")
			}
			text := source + support
			if !enabled {
				if strings.Contains(text, "sr_dsp1_project06_read(cpu,") {
					t.Errorf("packed=%t: lowered reads with projection disabled", packed)
				}
				continue
			}
			if got := strings.Count(text, "sr_dsp1_project06_read(cpu,"); got != 4 {
				t.Errorf("packed=%t: got %d projection calls, want 4", packed, got)
			}
			for _, want := range []string{"0x00, 0x7000u, 1u", "0x80, 0x7000u, 2u", "0x9f, 0x6000u, 2u", "cpu->DB, 0x6000u, 2u"} {
				if !strings.Contains(text, "sr_dsp1_project06_read(cpu, "+want+")") {
					t.Errorf("packed=%t missing projection read %s", packed, want)
				}
			}
		}
	}
}

func TestProjectionLongStatusKeepsPollWait(t *testing.T) {
	// REP #$20 / LDA $00:7000 / BPL back to the read / RTS.
	data := []byte{0xc2, 0x20, 0xaf, 0, 0x70, 0, 0x10, 0xfa, 0x60}
	context := codegen.NewContext()
	context.DSP1ProjectionIR = true
	context.Compact = codegen.NewCompactCatalog()
	source := emitTestFunction(t, data, FunctionOptions{Name: "ProjectionWait", Codegen: context})
	_, support := context.Compact.Sources(nil)
	if !strings.Contains(source+support, "sr_dsp1_project06_read(cpu, 0x00, 0x7000u, 2u)") ||
		!strings.Contains(source, "cpu_poll_wait(cpu, 0x008002u, 0x007000u, 2u); goto L_8002_") {
		t.Fatal("long status poll lost its bank or wait edge:\n" + source)
	}
}
