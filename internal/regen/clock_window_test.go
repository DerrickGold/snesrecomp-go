package regen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Four conditional rejects and an unconditional backedge. Changing the
// clock contract must leave the original labels and clock table intact.
func TestResumableClockWindowEmission(t *testing.T) {
	opts := promotedOptions(t, map[uint32][]byte{
		0x8000: {0xa5, 0x10, 0xf0, 0x0e, 0xa5, 0x11, 0xf0, 0x0a,
			0xa5, 0x12, 0xf0, 0x06, 0xa5, 0x13, 0xf0, 0x02, 0x80, 0xee, 0x60},
	}, "func TestCycle 8000 entry_mx:1,1\n")
	opts.PromotedReport = ""
	opts.ClockWindows = true
	opts.CompactCode = true
	if err := os.WriteFile(filepath.Join(opts.ConfigDir, "compact-code.json"), []byte(`"shipping"`), 0600); err != nil {
		t.Fatal(err)
	}
	opts.ClockHeader = filepath.Join(t.TempDir(), "clocks.h")
	invalid := func(msg string) {
		t.Helper()
		if _, err := Run(opts); err == nil || !strings.Contains(err.Error(), msg) {
			t.Fatalf("want %s, got %v", msg, err)
		}
	}
	invalid("--clock-windows requires --clock-hints")
	opts.ClockHints = true
	invalid("--clock-windows requires -floops")
	opts.ExperimentalSemanticIR = "loops"
	read := func(file string) string {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	opts.ClockReport = filepath.Join(t.TempDir(), "clocks.json")
	var rows []clockBlock
	for _, packed := range []bool{false, true} {
		if packed {
			if err := os.WriteFile(filepath.Join(opts.ConfigDir, "compact-hot-pcs.txt"), []byte("008400\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		opts.ExperimentalPackedFlow = packed
		for _, enabled := range []bool{true, false} {
			opts.ClockWindows = enabled
			if _, err := Run(opts); err != nil {
				t.Fatal(err)
			}
			src := read(filepath.Join(opts.OutputDir, "bank00_v2.c"))
			helper := read(filepath.Join(opts.OutputDir, "compact_v2.c"))
			// The semantic source hash changes with emission. Compare
			// the original timing rows directly, including width and flags.
			var report clockReport
			if err := json.Unmarshal([]byte(read(opts.ClockReport)), &report); err != nil {
				t.Fatal(err)
			}
			if len(report.Blocks) == 0 {
				t.Fatal("no clocks")
			}
			if rows == nil {
				rows = report.Blocks
			}
			if !slices.Equal(rows, report.Blocks) {
				t.Fatalf("changed guest estimates packed=%v windows=%v", packed, enabled)
			}
			if strings.Contains(src, "switch (sr_compact_clock_window_") != enabled ||
				strings.Contains(helper, "sr_clock_window_open(real, ") != enabled {
				t.Fatalf("packed=%v windows=%v mismatched caller or helper\n%s", packed, enabled, src[:min(len(src), 1200)])
			}
			if !enabled {
				continue
			}
			pos := strings.Index(src, "switch (sr_compact_clock_window_")
			rest := src[pos:]
			if strings.Count(helper, "sr_clock_window_next(") != 5 || !strings.Contains(rest, "goto L_8012_M1X1;") || !strings.Contains(rest, "L_8004_M1X1:") {
				t.Fatalf("missing interior or external continuation\n%s", rest[:min(1000, len(rest))])
			}
			if !strings.Contains(rest, "cpu_trace_block_clocked(cpu,") && !strings.Contains(rest, "sr_compact_run_block_clocked(cpu,") {
				t.Fatal("missing ordinary checkpoint after refusal")
			}
		}
	}
}
