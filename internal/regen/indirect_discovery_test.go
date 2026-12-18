package regen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
)

func TestIndirectDiscoveryPolicy(t *testing.T) {
	if d, err := newIndirectDiscovery(Options{}); err != nil || d != nil {
		t.Fatalf("defaults: %v %v", d, err)
	}
	for _, o := range []Options{
		{IndirectTargetReport: "roots.json"},
		{IndirectSourceRanges: [][2]uint32{{0, 99}}},
		{ExperimentalCallbackRecords: true, IndirectSourceRanges: [][2]uint32{{99, 1}}},
		{ExperimentalPushedTables: true, OnlyBanks: map[byte]struct{}{1: {}}},
	} {
		if _, err := newIndirectDiscovery(o); err == nil {
			t.Fatalf("accepted inconsistent options %+v", o)
		}
	}
	o := Options{ExperimentalCommandStreams: true, ROMPath: "test.sfc", IndirectTargetReport: "test.sfc"}
	if o.validateReportPaths() == nil {
		t.Fatal("accepted ROM as report")
	}
	o.IndirectTargetReport = "roots.json"
	o.ProgramReport = "roots.json"
	if o.validateReportPaths() == nil {
		t.Fatal("two reports share one path")
	}
}

func TestIndirectDiscoveryAdmission(t *testing.T) {
	repo := pushedFixture()
	repo.canonical = map[uint32]map[[2]uint8]struct{}{0x18900: {{0, 1}: {}}}
	repo.nativeReturnBarriers = [][2]uint32{{0x18111, 0x18114}}
	repo.allDataRegions = []decoder.DataRegion{{Bank: 1, Start: 0x8270, End: 0x8275}}
	d, err := newIndirectDiscovery(Options{ExperimentalCallbackRecords: true, IndirectSourceRanges: [][2]uint32{{10, 20}, {30, 40}}})
	if err != nil {
		t.Fatal(err)
	}
	demands := map[codegen.Variant]variantDemandEvidence{}
	for _, tc := range []struct {
		address, src uint32
		want         string
	}{
		{0x18910, 9, "filtered"}, {0x18910, 21, "filtered"},
		{0x18900, 10, "authored-other-width"}, {0x818900, 10, "authored-other-width"},
		{0x18112, 10, "blocked"}, {0x818112, 11, "blocked"}, {0x18272, 11, "blocked"},
		{0x28000, 40, "unconfigured-bank"}, {0x18910, 30, "requested"}, {0x18910, 20, "requested"},
	} {
		r := indirectRoot{Target: decoder.Variant{Address: tc.address, M: 1}, Source: tc.src, Site: 0x18200, Kind: "test"}
		d.add(repo, demands, r)
		if d.candidates[r] != tc.want {
			t.Errorf("%+v classified %q", tc, d.candidates[r])
		}
	}
	if len(demands) != 1 {
		t.Fatalf("unexpected demands %+v", demands)
	}
	if e, ok := demands[codegen.Variant{Address: 0x18910, M: 1}]; !ok || e.Static || e.Canonical {
		t.Fatalf("unexpected evidence %+v", demands)
	}
}

func TestIndirectReportStable(t *testing.T) {
	dir := t.TempDir()
	image := pushedFixture().image
	image[0x8999], image[0xcab] = 0x6b, 0x6b
	for name, b := range map[string][]byte{"test.sfc": image, "bank00.cfg": []byte("bank = 00\nfunc Pick 8000 entry_mx:1,0\n"), "bank01.cfg": []byte("bank = 01\n")} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	o := Options{ROMPath: filepath.Join(dir, "test.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"),
		ExperimentalPushedTables: true, ExperimentalCallbackRecords: true, ExperimentalCommandStreams: true, ExperimentalDirectWidthDemand: true,
		IndirectTargetReport: filepath.Join(dir, "evidence.json"), IndirectSourceRanges: [][2]uint32{{0x8840, 0x8847}}}
	var first []byte
	for _, jobs := range []int{1, 4} {
		o.Jobs = jobs
		if _, err := Run(o); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(o.IndirectTargetReport)
		if err != nil {
			t.Fatal(err)
		}
		if first != nil && !bytes.Equal(first, got) {
			t.Fatalf("inconsistent evidence across workers: %s vs %s", first, got)
		}
		first = got
		var report struct {
			Candidates []struct{ Target, Status string }
		}
		if err := json.Unmarshal(got, &report); err != nil {
			t.Fatal(err)
		}
		if len(report.Candidates) != 3 || report.Candidates[0].Status != "filtered" || report.Candidates[1].Status != "requested" || report.Candidates[2].Status != "filtered" {
			t.Fatalf("report %s", got)
		}
		if bytes.Contains([]byte(outputOf(t, o)), []byte("bank_00_8CAB")) {
			t.Fatal("filtered root still emitted")
		}
	}
}
