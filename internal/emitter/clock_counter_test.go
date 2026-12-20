package emitter

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
)

func TestClockCounterPaths(t *testing.T) {
	for _, tc := range []struct {
		name string
		ops  []byte
		kind string
	}{
		{"count", []byte{0xca, 0xd0, 0xfd, 0x60}, "CLOCK_COUNTER"},
		{"shift", []byte{0x0a, 0x88, 0xd0, 0xfc, 0x60}, "CLOCK_SHIFT"},
		{"fused", []byte{0x4a, 0x4a, 0xca, 0xd0, 0xfb, 0x60}, "CLOCK_SHIFT"},
		// A short counter nested in a larger clear loop. The outer step
		// and all branches remain present on the fallback path.
		{"video", []byte{0xa0, 0, 0x8d, 0x18, 0x21, 0x8d, 0x19, 0x21, 0x88, 0xd0, 0xf7, 0xca, 0xd0, 0xf2, 0x60}, "CLOCK_VRAM"},
		{"wrong port", []byte{0x8d, 0x18, 0x21, 0x8d, 0x1a, 0x21, 0x88, 0xd0, 0xf7, 0x60}, ""},
		{"indexed port", []byte{0x9d, 0x18, 0x21, 0x8d, 0x19, 0x21, 0x88, 0xd0, 0xf7, 0x60}, ""},
		{"carry input", []byte{0x2a, 0x88, 0xd0, 0xfc, 0x60}, ""},
		{"invalid condition", []byte{0x0a, 0x88, 0xf0, 0xfc, 0x60}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, packed := range []bool{false, true} {
				for _, enabled := range []bool{false, true} {
					c := codegen.NewCompactCatalog()
					if packed {
						c = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{0x008100: {}})
					}
					c.PackedFlow = true
					c.ClockHints = true
					c.ClockCounters = enabled
					c.Semantic.Loops = true
					ctx := codegen.NewContext()
					ctx.Compact = c
					ctx.TuneCompactIR = true
					ctx.ComposeCompactIR = true
					body := emitTestFunction(t, tc.ops, FunctionOptions{Name: "Trial", Codegen: ctx, StripEntryNames: true, OutlineFunctionEntry: true})
					h, support := c.Sources(nil)
					want := enabled && tc.kind != ""
					if strings.Contains(body, "if (sr_compact_counted_loop_") != want ||
						want && (!strings.Contains(h, "SNESRECOMP_SEMANTIC_"+tc.kind+" 1") || !strings.Contains(support, "sr_clock_try_")) {
						t.Fatalf("packed=%v enabled=%v: missing or unexpected counter guard:\n%s\n%s", packed, enabled, body, h)
					}
				}
			}
		})
	}
}

func TestClockCounterHookBoundary(t *testing.T) {
	c := codegen.NewCompactCatalog()
	c.ClockHints, c.ClockCounters, c.Semantic.Loops = true, true, true
	ctx := codegen.NewContext()
	ctx.Compact = c
	body := emitTestFunction(t, []byte{0x0a, 0x88, 0xd0, 0xfc, 0x60}, FunctionOptions{
		Name: "Hooked", Codegen: ctx, StripEntryNames: true, OutlineFunctionEntry: true,
		HLEDispatch: map[uint16]string{0x8001: "Observe"},
	})
	if strings.Contains(body, "if (sr_compact_counted_loop_") {
		t.Fatalf("shortcut bypassed a hooked instruction:\n%s", body)
	}
}
