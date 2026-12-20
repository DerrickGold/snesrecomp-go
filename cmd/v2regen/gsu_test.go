package main

import (
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/gsu/launch"
)

func TestGSUDiscoveryAndManualEntries(t *testing.T) {
	dir := t.TempDir()
	rom := filepath.Join(dir, "test.smc")
	out := filepath.Join(dir, "gsu.c")
	report := filepath.Join(dir, "gsu.json")
	image := make([]byte, 512+0x8000)
	header := image[512+0x7fc0:]
	header[0x15], header[0x16], header[0x1c], header[0x1d] = 0x20, 0x13, 0xff, 0xff
	// Two CPU launch candidates for one GSU program. The synthetic ROM
	// contains STOP at both the inferred and explicit entries.
	for _, off := range []int{0x200, 0x400} {
		copy(image[512+off:], []byte{0xa9, 0, 0xa2, 0x30, 0x80, 0x8d, 0x34, 0x30, 0x8e, 0x1e, 0x30})
	}
	if err := os.WriteFile(rom, image, 0600); err != nil {
		t.Fatal(err)
	}
	check := func(want []uint32, candidates int, flags ...string) {
		t.Helper()
		args := []string{"gsu", "--rom", rom, "--report", report}
		if err := run(append(args, flags...)); err != nil {
			t.Fatal(err)
		}
		var got struct {
			Entries  []uint32
			Launches []launch.Candidate
			Program  struct{ Instructions int }
		}
		data, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Entries, want) || len(got.Launches) != candidates || got.Program.Instructions < len(want) {
			t.Fatalf("report: %+v", got)
		}
	}
	check([]uint32{0x8030}, 2, "--out", out, "--hook", "00:8030")
	var selected struct{ Program struct{ Hooks []uint32 } }
	inventory, err := os.ReadFile(report)
	if err != nil || json.Unmarshal(inventory, &selected) != nil || !slices.Equal(selected.Program.Hooks, []uint32{0x8030}) {
		t.Fatalf("missing hook in report: %s", inventory)
	}
	if st, err := os.Stat(out); err != nil || st.Size() == 0 {
		t.Fatalf("generated C: %v %v", st, err)
	}
	check([]uint32{0x8010, 0x8020}, 0, "--entry", "00:8020", "--entry", "00:8010", "--entry", "00:8020")
	header[0x16] = 2
	if err := os.WriteFile(rom, image, 0600); err != nil {
		t.Fatal(err)
	}
	check([]uint32{0x8010}, 0, "--entry", "00:8010")
}

func TestGSURejectsInvalidRequests(t *testing.T) {
	dir := t.TempDir()
	rom := filepath.Join(dir, "test.sfc")
	out := filepath.Join(dir, "out.c")
	image := make([]byte, 0x8000)
	image[0] = 1 // NOP, followed by STOP
	if err := os.WriteFile(rom, image, 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"gsu", "--help"}); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("missing help: %v", err)
	}
	for _, test := range []struct {
		args []string
		want string
	}{
		{nil, "--out"},
		{[]string{"--out", out, "--entry", "00:8000", "--hook", "8000"}, "bank"},
		{[]string{"--out", out, "--entry", "00:8000", "--hook", "00:8002"}, "not a decoded instruction"},
		{[]string{"--out", out}, "header"},
		{[]string{"--out", out, "--entry", "8000"}, "bank"},
		{[]string{"--out", out, "--entry", "00:8000", "--exclude-entry", "60:8000"}, "outside executable ROM"},
		{[]string{"--out", out, "--entry", "00:8000", "--exclude-entry", "00:8001"}, "not a selected launch root"},
		{[]string{"--out", out, "--entry", "00:8000", "--exclude-entry", "00:8000"}, "all launch roots"},
		{[]string{"--out", out, "--entry", "00:8000", "--max-instructions", "0"}, "positive"},
		{[]string{"--out", out, "--entry", "00:8000", "--max-instructions", "1"}, "exceeds"},
		{[]string{"--out", out, "--report", out}, "distinct"},
		{[]string{"--report", rom}, "distinct"},
	} {
		err := run(append([]string{"gsu", "--rom", rom}, test.args...))
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%v: got %v, want %q", test.args, err, test.want)
		}
	}
	image[0x7fd5], image[0x7fd6], image[0x7fdc], image[0x7fdd] = 0x20, 0x14, 0xff, 0xff
	if err := os.WriteFile(rom, image, 0600); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"regen", "--rom", rom, "--cfg-dir", dir, "--out-dir", filepath.Join(dir, "gen")}); err == nil || !strings.Contains(err.Error(), "Super FX") {
		t.Fatalf("missing 65816 guard: %v", err)
	}
	if err := run([]string{"gsu", "--rom", rom, "--out", out}); err == nil || !strings.Contains(err.Error(), "no candidate") {
		t.Fatalf("missing launch evidence: %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("rejected translation left an output")
	}
}

func TestGSUFailedEmission(t *testing.T) {
	out := filepath.Join(t.TempDir(), "original.c")
	if err := os.WriteFile(out, []byte("saved"), 0600); err != nil {
		t.Fatal(err)
	}
	err := writeGSU(out, func(w io.Writer) error {
		_, _ = io.WriteString(w, "partial")
		return io.ErrUnexpectedEOF
	})
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(out); err != nil || string(got) != "saved" {
		t.Fatalf("overwrote previous output %q: %v", got, err)
	}
}

func TestGSUGuardedLoopOptIn(t *testing.T) {
	dir := t.TempDir()
	rom, out, report := filepath.Join(dir, "test.sfc"), filepath.Join(dir, "out.c"), filepath.Join(dir, "report.json")
	// Read and advance ROM, add, store and exit on a data-dependent branch.
	image := make([]byte, 0x8000)
	copy(image, []byte{0x2f, 0x1d, 0xef, 0xde, 0x55, 0x32, 0xe4, 0x08, 3, 1, 0x3c, 1, 0})
	if err := os.WriteFile(rom, image, 0600); err != nil {
		t.Fatal(err)
	}
	for _, enable := range []bool{false, true} {
		args := []string{"gsu", "--rom", rom, "--entry", "00:8000", "--out", out, "--report", report,
			"--experimental-edge-locals", "--experimental-loop-components", "--experimental-math", "--experimental-paired-branches"}
		if enable {
			args = append(args, "--experimental-guarded-loops")
		}
		if err := run(args); err != nil {
			t.Fatal(err)
		}
		generated, err := os.ReadFile(out)
		if err != nil || strings.Contains(string(generated), "sr_gsu_peek_rom_stream(") != enable {
			t.Fatalf("guarded loops %t: %v", enable, err)
		}
		rows, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}
		var data struct {
			Program struct {
				Heads []uint32 `json:"guarded_loops"`
				Count int      `json:"guarded_instructions"`
			}
		}
		if err := json.Unmarshal(rows, &data); err != nil {
			t.Fatal(err)
		}
		if enable {
			if !slices.Equal(data.Program.Heads, []uint32{0x8002}) || data.Program.Count != 9 {
				t.Fatalf("selected %+v", data.Program)
			}
		} else if data.Program.Count != 0 || len(data.Program.Heads) != 0 {
			t.Fatal("unexpected guarded path")
		}
	}
}

func TestGSUStreamOptIn(t *testing.T) {
	dir := t.TempDir()
	rom, out := filepath.Join(dir, "test.sfc"), filepath.Join(dir, "out.c")
	data := make([]byte, 0x8000)
	copy(data, []byte{0x2f, 0x1d, 0xef, 0xde, 0x3d, 0xef, 0xde, 0x31, 0xd1, 0x3c, 0xd1})
	if err := os.WriteFile(rom, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, enable := range []bool{false, true} {
		args := []string{"gsu", "--rom", rom, "--entry", "00:8000", "--out", out}
		if enable {
			args = append(args, "--experimental-rom-streams")
		}
		if err := run(args); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(out)
		if err != nil || strings.Contains(string(b), "sr_gsu_linear_rom_stream(") != enable ||
			!strings.Contains(string(b), "sr_gsu_linear_rom_pair(") {
			t.Fatalf("stream selection %t: %v", enable, err)
		}
	}
}

func TestGSUExcludeEntry(t *testing.T) {
	dir := t.TempDir()
	rom, report := filepath.Join(dir, "test.sfc"), filepath.Join(dir, "coverage.json")
	image := make([]byte, 0x8000)
	header := image[0x7fc0:]
	header[0x15], header[0x16], header[0x1c], header[0x1d] = 0x20, 0x13, 0xff, 0xff
	for i, lo := range []byte{0x30, 0x31, 0x40} {
		copy(image[0x200+i*0x200:], []byte{0xa9, 0, 0xa2, lo, 0x80, 0x8d, 0x34, 0x30, 0x8e, 0x1e, 0x30})
	}
	image[0x30] = 1 // NOP followed by the STOP shared with the excluded root.
	if err := os.WriteFile(rom, image, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"gsu", "--rom", rom, "--report", report, "--hook", "00:8031",
		"--exclude-entry", "00:8040", "--exclude-entry", "00:8031", "--exclude-entry", "00:8040"}
	for _, candidates := range []int{3, 0} {
		if candidates == 0 {
			args = append(args, "--entry", "00:8030", "--entry", "00:8031", "--entry", "00:8040")
		}
		if err := run(args); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Entries  []uint32
			Excluded []uint32 `json:"excluded_entries"`
			Launches []launch.Candidate
			Program  struct {
				Instructions int
				Hooks        []uint32
			}
		}
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got.Entries, []uint32{0x8030}) || !slices.Equal(got.Excluded, []uint32{0x8031, 0x8040}) ||
			len(got.Launches) != candidates || got.Program.Instructions != 2 || !slices.Equal(got.Program.Hooks, []uint32{0x8031}) {
			t.Errorf("incorrect root filtering or launch evidence: %+v", got)
		}
	}
}

func TestGSUOptionalLoopPasses(t *testing.T) {
	dir := t.TempDir()
	rom, report := filepath.Join(dir, "test.sfc"), filepath.Join(dir, "coverage.json")
	image := make([]byte, 0x8000)
	copy(image, []byte{0xac, 4, 0x2f, 0x1d, 0x45, 0xd5, 0xd5, 0x3c, 1, 0x3d, 0x4c, 0xa0, 7, 0xd3, 0})
	if err := os.WriteFile(rom, image, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"gsu", "--rom", rom, "--report", report, "--out", filepath.Join(dir, "program.c"),
		"--entry", "00:8000", "--experimental-loop-components", "--experimental-edge-locals", "--experimental-paired-branches",
		"--experimental-mask-loops", "--experimental-guarded-loops", "--experimental-region-layout", "--experimental-math"}
	for _, tc := range []struct{ even, dead bool }{
		{false, false}, {true, false}, {false, true}, {true, true},
	} {
		flags := slices.Clone(args)
		if tc.even {
			flags = append(flags, "--experimental-even-ram")
		}
		if tc.dead {
			flags = append(flags, "--experimental-dead-pixel-reads")
		}
		if err := run(flags); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Program struct {
				Even int      `json:"even_word_accesses"`
				Dead []uint32 `json:"dead_pixel_reads"`
			}
		}
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if (got.Program.Even > 0) != tc.even || (len(got.Program.Dead) > 0) != tc.dead {
			t.Errorf("options=%+v report=%+v", tc, got)
		}
	}
}
