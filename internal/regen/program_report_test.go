package regen

import (
	"encoding/json"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func readProgramReport(t *testing.T, path string) ProgramReport {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var r ProgramReport
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// outputOf joins all generated C, to see whether two runs wrote the same.
func outputOf(t *testing.T, options Options) string {
	t.Helper()
	var b strings.Builder
	files, err := filepath.Glob(filepath.Join(options.OutputDir, "*.[ch]"))
	if err != nil || len(files) == 0 {
		t.Fatal(err, len(files))
	}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString(filepath.Base(path) + "\n" + string(data))
	}
	return b.String()
}

func TestProgramReport(t *testing.T) {
	for _, passes := range [][]string{nil, {"promote-state"}} {
		options := promotedOptions(t, choiceProgram, choiceConfig)
		options.PromotedReport, options.Optimization.Overrides = "", passes
		if _, err := Run(options); err != nil {
			t.Fatal(err)
		}
		plain := outputOf(t, options)
		options.ProgramReport = filepath.Join(t.TempDir(), "program.json")
		if _, err := Run(options); err != nil {
			t.Fatal(err)
		}
		if outputOf(t, options) != plain {
			t.Errorf("%v: the report changed the generated C", passes)
		}
		r := readProgramReport(t, options.ProgramReport)
		if r.Version != ProgramReportVersion || r.ROM.Bytes != 0x8000 || len(r.ROM.SHA256) != 64 {
			t.Errorf("header: %+v", r.ROM)
		}
		find := func(pc uint32) (int, ReportRoutine) {
			i := slices.IndexFunc(r.Routines, func(x ReportRoutine) bool { return x.PC == pc && !x.SharedPart && x.Runs != ReportRuns{} })
			if i < 0 {
				t.Fatalf("no routine at %06X", pc)
			}
			return i, r.Routines[i]
		}
		frame, f := find(0x8100)
		busy, b := find(0x8140)
		_, once := find(0x8180)
		_, reset := find(0x8000)
		if f.Runs != (ReportRuns{MainLoop: 1}) || b.Runs != (ReportRuns{MainLoop: 8}) || once.Runs != (ReportRuns{Startup: 1}) {
			t.Errorf("runs: %+v, %+v, %+v", f.Runs, b.Runs, once.Runs)
		}
		if !(b.Weight > f.Weight && f.Weight > once.Weight) {
			t.Errorf("weights: %v %v %v", b.Weight, f.Weight, once.Weight)
		}
		if len(f.Calls) != 1 || f.Calls[0] != (ReportCall{Routine: busy, Times: 8}) {
			t.Errorf("calls of 8100: %+v", f.Calls)
		}
		if !slices.ContainsFunc(reset.Calls, func(c ReportCall) bool { return c.Routine == frame && !c.Jump }) {
			t.Errorf("calls of the reset routine: %+v", reset.Calls)
		}
		if (b.Fast != "") != (passes != nil) || (b.Fallback != "") != (passes != nil) {
			t.Errorf("%v: names of 8140: %+v", passes, b)
		}
		// Busy reads $10 and $12 and writes $10, eight times.
		if len(r.WorkRAM) == 0 || r.WorkRAM[0] != (ReportRAM{First: 0, Bytes: 32, Reads: 16, Writes: 8}) {
			t.Errorf("work RAM: %+v", r.WorkRAM)
		}
		for _, x := range r.Routines {
			for _, h := range x.Helpers {
				if h.Helper >= len(r.Helpers) || h.Places < 1 {
					t.Errorf("%s: helper %+v", x.Function, h)
				}
			}
			for _, c := range x.Calls {
				if c.Routine >= len(r.Routines) || math.IsNaN(c.Times) {
					t.Errorf("%s: call %+v", x.Function, c)
				}
			}
		}
		if len(r.Helpers) == 0 {
			t.Error("no helpers")
		}
	}
}

// TestProgramReportRestart has a routine that starts the game again, which must
// not turn the whole program into one loop.
func TestProgramReportRestart(t *testing.T) {
	code := maps.Clone(choiceProgram)
	// LDA $18, BEQ +4, JML $008000, RTS
	code[0x8140] = []byte{0xa5, 0x18, 0xf0, 0x04, 0x5c, 0x00, 0x80, 0x00, 0x60}
	options := promotedOptions(t, code, choiceConfig)
	code[0x8100] = []byte{0x8d, 0x00, 0x60, 0xad, 0x05, 0x21, 0xa2, 0x08, 0x00, 0x20, 0x40, 0x81, 0xca, 0xd0, 0xfa, 0x60} // STA $6000, LDA $2105, then as before
	options = promotedOptions(t, code, choiceConfig)
	options.PromotedReport, options.ProgramReport = "", filepath.Join(t.TempDir(), "program.json")
	if _, err := Run(options); err != nil {
		t.Fatal(err)
	}
	report := readProgramReport(t, options.ProgramReport)
	if want := []ReportRAM{{First: 0x2100, Bytes: 256, Reads: 1}, {First: 0x6000, Bytes: 256, Writes: 1}}; !slices.Equal(report.Hardware, want) {
		t.Errorf("hardware: got %+v, want %+v", report.Hardware, want)
	}
	for _, r := range report.Routines {
		if r.M != 0 || r.X != 0 {
			continue
		}
		if want := map[uint32]ReportRuns{0x8100: {MainLoop: 1}, 0x8140: {MainLoop: 8}, 0x8180: {Startup: 1}}[r.PC]; want != (ReportRuns{}) && r.Runs != want {
			t.Errorf("%06X: got %+v, want %+v", r.PC, r.Runs, want)
		}
	}
}

// TestProgramReportGuide wants every field of the report in the guide, and the
// version that this code writes.
func TestProgramReportGuide(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "PROGRAM_REPORT.md"))
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile("program_report.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile("`json:\"(\\w+)").FindAllStringSubmatch(string(source), -1) {
		if !strings.Contains(string(data), "`"+m[1]+"`") {
			t.Errorf("the guide does not describe %q", m[1])
		}
	}
	if !strings.Contains(string(data), "\"version\": 1") || ProgramReportVersion != 1 {
		t.Error("the guide shows another version")
	}
}
