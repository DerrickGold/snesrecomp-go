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

func TestPackedFamilySplitRegeneration(t *testing.T) {
	// A mix of short and long offsets, each handled by the same load or
	// store family. Changing the cutoff must not break a family apart.
	opts := promotedOptions(t, map[uint32][]byte{
		0x8000: {
			0xa5, 0x10, 0x85, 0x20, // LDA/STA direct
			0xad, 0xff, 0x0f, 0x8d, 0x00, 0x10, // absolute
			0xbd, 0xff, 0xff, 0x9d, 0x12, 0x34, // absolute,X
			0xe8, 0x88, 0x60, // INX, DEY, RTS
		},
	}, "func Entry 8000 entry_mx:1,1\n")
	opts.CompactCode = true
	opts.Optimization.Level = "Oz"
	opts.Optimization.Profile = "shipping"
	opts.PromotedReport = ""
	opts.ProgramReport = filepath.Join(t.TempDir(), "program.json")
	var ranks []int
	var pool string
	for _, fast := range []int{0, 3, 2} {
		opts.Jobs = fast + 1
		opts.ExperimentalPackedFastCount = fast
		opts.ExperimentalSecondaryCalls = fast != 0
		if _, err := Run(opts); err != nil {
			t.Fatal(err)
		}
		r := readProgramReport(t, opts.ProgramReport).PackedExecutor
		out := outputOf(t, opts)
		_, tail, ok := strings.Cut(out, "const uint8 sr_compact_run_data[")
		data, _, end := strings.Cut(tail, "\n};")
		if !ok || !end || r == nil || !strings.Contains(out, "PACKED_FAMILIES 4\n") ||
			!strings.Contains(out, "PACKED_LITERALS 1\n") || !strings.Contains(out, "PACKED_NARROW 1\n") {
			t.Fatalf("missing packed family fixture: %+v", r)
		}
		if fast == 0 {
			ranks, pool = r.HandlerUses, data
			if !r.AutoSplit || r.SecondaryCalls || r.PrimaryHandlers != len(ranks) || !slices.Equal(ranks, []int{3, 3, 1, 1}) {
				t.Fatalf("unsplit families: %+v", r)
			}
		} else if !slices.Equal(ranks, r.HandlerUses) || pool != data || r.AutoSplit || !r.SecondaryCalls || r.PrimaryHandlers != fast {
			t.Fatalf("cutoff %d changed grouped records or ranks: %+v, original %v", fast, r, ranks)
		}
	}
}
