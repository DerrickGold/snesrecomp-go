package emitter

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestNativeDeadNZ(t *testing.T) {
	for _, width := range []uint8{0, 1} {
		load := func(n byte) []byte {
			b := []byte{0xa9, n}
			if width == 0 {
				b = append(b, 0)
			}
			return b
		}
		emit := func(flag bool, gap []byte, hook bool) *FunctionResult {
			t.Helper()
			body := append(load(0), gap...)
			site := uint16(0x8000 + len(body))
			body = append(body, load(1)...)
			image := make(rom.Image, 0x8000)
			copy(image, append(body, 0x60))
			opt := FunctionOptions{Name: "DeadNZ", EliminateDeadNZ: flag}
			if hook {
				opt.HLEDispatch = map[uint16]string{site: "Observer"}
			}
			r, err := EmitFunction(image, 0, 0x8000, width, width, opt)
			if err != nil {
				t.Fatal(err)
			}
			return r
		}
		plain, reduced := emit(false, nil, false), emit(true, nil, false)
		if plain.RemovedNZ != 0 || reduced.RemovedNZ != 1 ||
			strings.Count(plain.Source, "cpu->P & ~0x82") != 2 || strings.Count(reduced.Source, "cpu->P & ~0x82") != 1 ||
			strings.Count(reduced.Source, "cpu_write_a_m") != 2 || !strings.Contains(reduced.Source, "cpu_trace_block") {
			t.Fatalf("M%d: expected one overwritten NZ and both loads\n%s", width, reduced.Source)
		}
		for _, gap := range [][]byte{
			{0x8d, 0x00, 0x21},       // STA MMIO
			{0xad, 0x10, 0x42, 0x08}, // LDA MMIO, PHP
			{0x08},                   // PHP
			{0x80, 0},                // BRA to the next instruction, introducing a block checkpoint
			{0xd0, 0},                // BNE reads Z
		} {
			before, after := emit(false, gap, false), emit(true, gap, false)
			if before.Source != after.Source || after.RemovedNZ != 0 {
				t.Fatalf("M%d gap %x changed observed flag updates\n%s", width, gap, after.Source)
			}
		}
		if r := emit(true, nil, true); r.RemovedNZ != 0 {
			t.Fatal("crossed an instruction hook")
		}
	}
}

func TestNativeDeadNZLeavesCompactLoweringUnchanged(t *testing.T) {
	body := []byte{0xa9, 0, 0xa9, 1, 0x60}
	for _, compose := range []bool{false, true} {
		run := func(flag bool) string {
			c := codegen.NewContext()
			c.Compact = codegen.NewCompactCatalog()
			c.ComposeCompactIR = compose
			source := emitTestFunction(t, body, FunctionOptions{Name: "AlreadyCompact", EliminateDeadNZ: flag, Codegen: c})
			h, defs := c.Compact.Sources(nil)
			return source + h + defs
		}
		if run(false) != run(true) {
			t.Fatalf("changed compact code, composed = %v", compose)
		}
	}
}

func TestDisableCompactNZPruning(t *testing.T) {
	image := make(rom.Image, 0x8000)
	copy(image, []byte{0xa9, 0, 0xa9, 1, 0x60})
	for _, disable := range []bool{false, true} {
		c := codegen.NewContext()
		c.Compact = codegen.NewCompactCatalog()
		r, err := EmitFunction(image, 0, 0x8000, 1, 1, FunctionOptions{
			Name: "CompactNZ", Codegen: c, EliminateDeadNZ: true, DisableCompactNZPruning: disable,
		})
		if err != nil {
			t.Fatal(err)
		}
		want := 1
		if disable {
			want = 0
		}
		if r.RemovedNZ != want {
			t.Fatalf("disabled=%t removed=%d", disable, r.RemovedNZ)
		}
	}
}
