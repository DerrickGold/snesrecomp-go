package regen

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestProgramReportPackedExecutor(t *testing.T) {
	opts := promotedOptions(t, choiceProgram, choiceConfig)
	opts.PromotedReport = ""
	report := filepath.Join(t.TempDir(), "program.json")
	opts.ProgramReport = report
	if _, err := Run(opts); err != nil {
		t.Fatal(err)
	}
	if r := readProgramReport(t, report); r.PackedExecutor != nil {
		t.Fatalf("native run has an executor: %+v", r.PackedExecutor)
	}
	data, err := os.ReadFile(report)
	if err != nil || strings.Contains(string(data), "packed_executor") {
		t.Fatal("optional packed_executor field present or unreadable", err)
	}

	opts.CompactCode = true
	opts.Optimization.Level = "O1"
	opts.Optimization.Overrides = []string{"packed-runs"}
	var ranks []int
	for _, fast := range []int{0, 1} {
		opts.ExperimentalPackedFastCount = fast
		opts.ExperimentalSecondaryCalls = fast != 0
		opts.ProgramReport = ""
		if _, err := Run(opts); err != nil {
			t.Fatal(err)
		}
		before := outputOf(t, opts)
		opts.ProgramReport = report
		if _, err := Run(opts); err != nil {
			t.Fatal(err)
		}
		if outputOf(t, opts) != before {
			t.Fatal("program report changed generated code")
		}
		r := readProgramReport(t, report).PackedExecutor
		if r == nil || len(r.HandlerUses) < 2 || r.HandlerUses[0] < 2 {
			t.Fatalf("missing handler census: %+v", r)
		}
		if fast == 0 {
			ranks = r.HandlerUses
			if !r.AutoSplit || r.SecondaryCalls || r.PrimaryHandlers != len(ranks) {
				t.Fatalf("unsplit: %+v", r)
			}
		} else if !slices.Equal(ranks, r.HandlerUses) || r.AutoSplit || !r.SecondaryCalls || r.PrimaryHandlers != fast {
			t.Fatalf("split changed ranks or policy: %+v", r)
		}
	}
}
