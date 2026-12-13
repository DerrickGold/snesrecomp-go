package emitter

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestNativeRegionBeforePacking(t *testing.T) {
	ctx := codegen.NewContext()
	cat := codegen.NewProfiledCompactCatalog(map[uint32]struct{}{0x8100: {}})
	ctx.Compact = cat
	cat.NativeRegions = 1
	ops := []ir.Op{ir.ConstI{Value: 0x11, Width: 1, Out: ir.Value{ID: 1}}, ir.WriteReg{Reg: ir.A, Src: ir.Value{ID: 1}}, ir.SetNZ{Src: ir.Value{ID: 1}, Width: 1}}
	code := make([]instructionIR, 4)
	for i := range code {
		code[i].decoded = &decoder.DecodedInstruction{Instruction: &cpu65816.Instruction{}}
		code[i].ops = []ir.Op{ir.IncReg{Reg: ir.X, Delta: 1}}
	}
	code[0].ops = ops
	for i := 0; i < 4; i++ {
		if _, n := nativeRegion(ctx, code); n != 0 {
			t.Fatal("enabled during discovery")
		}
	}
	if len(cat.RepeatedMacros()) != 0 {
		t.Fatal("M/X aliases counted as independent sites")
	}
	for i := 1; i <= 3; i++ {
		code[0].decoded.Instruction.Address = uint32(i)
		nativeRegion(ctx, code)
	}
	cat.SetMacroSelection(cat.RepeatedMacros())
	if s, n := nativeRegion(ctx, code); n != 4 || !strings.HasPrefix(s, "sr_compact_macro_") {
		t.Fatalf("lost region: %s, %d", s, n)
	}
	code[2].decoded.Instruction.DispatchOpen = true
	if _, n := nativeRegion(ctx, code); n != 0 {
		t.Fatal("crossed open dispatch")
	}
	code[2].decoded.Instruction.DispatchOpen = false
	for _, fence := range []ir.Op{ir.SepFlags{}, ir.Call{}, ir.PullReg{}, ir.Read{SitePC: 123}, ir.Transfer{Source: ir.A, Destination: ir.S}} {
		code[2].ops = []ir.Op{fence}
		if _, n := nativeRegion(ctx, code); n != 0 {
			t.Errorf("region crossed %T", fence)
		}
	}
}

func TestNativeRegionKeepsBlockEntry(t *testing.T) {
	data := []byte{0xe8, 0xe8, 0xe8, 0xe8, 0xe8, 0xe8, 0x60}
	for _, packed := range []bool{true, false} {
		ctx := codegen.NewContext()
		ctx.Compact = codegen.NewCompactCatalog()
		if packed {
			ctx.Compact = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{0x8100: {}})
		}
		options := FunctionOptions{Name: "NativeLong", Codegen: ctx}
		if out := emitTestFunction(t, data, options); packed && !strings.Contains(out, "sr_compact_run_block(") {
			t.Fatal("disabled option changed original packing")
		}
		ctx.Compact.NativeRegions = 1
		var ops []ir.Op
		for range 6 {
			ops = append(ops, ir.IncReg{Reg: ir.X, Delta: 1})
		}
		template, ok := ir.BindTemplate(ops)
		if !ok {
			t.Fatal("expected a representable template")
		}
		for _, ctx.CurrentSite = range []uint32{0x8000, 0x8200, 0x8400, 0x8600} {
			ctx.CompactRegion(template, 6)
		}
		ctx.Compact.SetMacroSelection(ctx.Compact.RepeatedMacros())
		out := emitTestFunction(t, data, options)
		if strings.Count(out, "sr_compact_macro_") != 1 || strings.Count(out, "WatchdogCheck();") != 1 || strings.Count(out, "cpu_trace_block(") != 1 || strings.Contains(out, "sr_compact_run_block(") {
			t.Fatalf("invalid entry sequence (packed=%t):\n%s", packed, out)
		}
	}
}

func TestNativeRegionAcceptsComposedInstructions(t *testing.T) {
	decoded := &decoder.DecodedInstruction{Instruction: &cpu65816.Instruction{}}
	seq := []instructionIR{
		{decoded, []ir.Op{ir.IncReg{Reg: ir.X, Delta: 5}}},
		{decoded, []ir.Op{ir.ShiftRun{Kind: ir.LSR, Width: 2, Count: 8}}},
		{decoded, []ir.Op{ir.Transfer{Source: ir.X, Destination: ir.Y}}},
		{decoded, []ir.Op{ir.IncReg{Reg: ir.Y, Delta: 0}}},
	}
	if _, n := nativeRegionTemplate(seq); n != 4 {
		t.Fatalf("composed sequence rejected, length %d", n)
	}
	for _, op := range []ir.Op{
		ir.ShiftRun{Kind: ir.LSR, Width: 2, Count: 9},
		ir.Transfer{Source: ir.A, Destination: ir.S},
		ir.IncReg{Reg: ir.Y, Delta: 9},
		ir.DSP1Projection{}, ir.Read{SitePC: 1, Width: 1},
	} {
		seq[1].ops = []ir.Op{op}
		if _, n := nativeRegionTemplate(seq); n != 0 {
			t.Fatalf("unsafe template accepted: %v", op)
		}
	}
}
