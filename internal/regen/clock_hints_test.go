package regen

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
)

func TestClockHints(t *testing.T) {
	opts := promotedOptions(t, map[uint32][]byte{
		0x8000: {0xa5, 0x12, 0x69, 0x14, 0x85, 0x16, 0x60},
		0x8010: {0xa9, 0xa5, 0x18, 0xa2, 0x3f, 0x60},
	}, "func Entry 8000 entry_mx:1,1\nfunc ColdRoutine 8010 entry_mx:1,1\n")
	opts.PromotedReport = ""
	opts.ClockHints = true
	if _, err := Run(opts); err == nil || !strings.Contains(err.Error(), "--clock-hints requires --clock-header") {
		t.Fatalf("missing header: %v", err)
	}
	opts.ClockHeader = filepath.Join(t.TempDir(), "clocks.h")
	opts.ClockReport = filepath.Join(t.TempDir(), "clocks.json")
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	run := func(hints bool) Report {
		t.Helper()
		opts.ClockHints = hints
		report, err := Run(opts)
		if err != nil {
			t.Fatal(err)
		}
		return report
	}
	for _, compact := range []bool{false, true} {
		opts.CompactCode = compact
		if compact {
			if err := os.WriteFile(filepath.Join(opts.ConfigDir, "compact-hot-pcs.txt"), []byte("008000\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		plain := run(false)
		before := outputOf(t, opts)
		header, report := read(opts.ClockHeader), read(opts.ClockReport)
		if strings.Contains(before, "_block_clocked(") {
			t.Fatal("hints leaked into ordinary generation")
		}
		hinted := run(true)
		if plain.SemanticSourceSHA256 != hinted.SemanticSourceSHA256 || header != read(opts.ClockHeader) || report != read(opts.ClockReport) {
			t.Fatal("presentation changed semantic source or timing rows")
		}
		got := outputOf(t, opts)
		opts.Jobs = 1
		run(true)
		if got != outputOf(t, opts) {
			t.Fatal("hinted program changed on repeat generation")
		}
		opts.Jobs = 2
		var rows clockReport
		if err := json.Unmarshal([]byte(report), &rows); err != nil {
			t.Fatal(err)
		}
		tags := clockTags(rows.Blocks)
		var c strings.Builder
		for _, pc := range []uint32{0x8000, 0x8010} {
			token := pc | uint32(tags[pc])<<24
			expect := fmt.Sprintf("cpu_trace_block_clocked(cpu, 0x%08Xu);", token)
			if compact && pc == 0x8010 {
				expect = fmt.Sprintf(", 0x%08Xu);", token)
				if !strings.Contains(got, "sr_compact_run_block_clocked(cpu, sr_compact_sequence_") || !strings.Contains(got, "#define sr_compact_run_block_clocked(") {
					t.Fatal("missing packed clock hook")
				}
			}
			if tags[pc] == 0 || !strings.Contains(got, expect) {
				t.Fatalf("missing %s in compact=%t", expect, compact)
			}
			fmt.Fprintf(&c, "assert(sr_clock_estimate_token(0x%08Xu,0,3,0,0,&cost,&ops));\n", token)
			fmt.Fprintf(&c, "{ uint32_t a = cost, b = ops; check(%du,0,3,0,0,a,b); }\n", pc)
		}
		checkClockC(t, header, c.String())
		run(false)
		if outputOf(t, opts) != before {
			t.Fatal("disabling hints changed emitted files")
		}
	}
}

func TestClockHintsSidecar(t *testing.T) {
	dir := t.TempDir()
	const file = "bank00_v2.c"
	const macro = "SNESRECOMP_NATIVE_FAMILY_GAME_RANDOM"
	src := familyWrapper("bank_00_84C0_M1X1", macro, "0084C0", "0084E0")
	banks := []*bankState{familyBank(0x00, 0x84C0, "Step", "StepAdmit", "game_random")}
	collect := func(body string) string {
		t.Helper()
		writeUnit(t, dir, file, body)
		out, err := nativeFamiliesSource(dir, banks)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	plain := collect(src)
	hinted := emitter.ClockPositions(src, map[uint32]uint8{0x84c0: 0xff})
	if !strings.Contains(hinted, "0xFF0084C0u") || collect(hinted) != plain {
		t.Fatal("clock hints changed native family metadata")
	}
}
