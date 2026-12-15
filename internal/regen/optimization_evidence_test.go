package regen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

func TestOptimizationEvidence(t *testing.T) {
	report := Report{RemovedNZ: 4, TailTransferSites: 8}
	native := optimizationEvidence(report, nil)
	if n, ok := native["dead-nz"]; !ok || n != 4 {
		t.Fatalf("missing native NZ count: %v", native)
	}
	if _, ok := native["outline-tail-transfers"]; ok {
		t.Fatal("reported ordinary inline tails as shared")
	}
	report.CompactCode = true
	report.SharedIRRoutineEntries = 3
	report.SharedIntersections.Regions = 2
	c := codegen.NewCompactCatalog()
	c.NoteSemantic("IRQ_REGISTERS", 5)
	c.NoteSemantic("IRQ_REGISTERS", 5)
	c.NoteSemantic("IRQ_REGISTERS", 9)
	c.NoteSemantic("CALL_CANDIDATE", 5)
	c.NoteSemantic("INTERRUPT_SAVES", 4)
	c.NoteSemantic("INTERRUPT_RESTORES", 4)
	c.NoteSemantic("INTERRUPT_RESTORES", 6)
	events := c.SemanticCounts()
	events["IRQ_REGISTERS"] = 99
	counts := optimizationEvidence(report, c)
	for key, want := range map[string]int{
		"outline-tail-transfers": 8, "share-ir-routines": 3, "share-intersections": 2,
		"interrupt-registers": 2, "interrupt-frames": 2, "calls": 0, "dead-nz": 4,
	} {
		if n, ok := counts[key]; !ok || n != want {
			t.Errorf("%q got (%d,%t), want %d", key, n, ok, want)
		}
	}
	if _, ok := counts["CALL_CANDIDATE"]; ok {
		t.Fatal("recorded a candidate as an optimization")
	}
	if _, ok := counts["tuned-ir"]; ok {
		t.Fatal("reported zero for an unmetered pass")
	}
	if c.SemanticCounts()["IRQ_REGISTERS"] != 2 {
		t.Fatal("mutating snapshot changed the catalog")
	}
}

func TestIROperationsFinalEmission(t *testing.T) {
	o := presetFixture(t)
	// The second carry write kills the first without an intervening observer.
	image := make([]byte, 32768)
	copy(image, []byte{0x18, 0x38, 0x60}) // CLC, SEC, RTS
	copy(image[16:], image[:3])           // Decoded but replaced by a native stub.
	cfg := "bank = 00\nfunc Start 8000 entry_mx:1,1\nfunc Special 8010 entry_mx:1,1\nhle_func 8010 HostRoutine\n"
	if err := os.WriteFile(filepath.Join(o.ConfigDir, "bank00.cfg"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(o.ROMPath, image, 0600); err != nil {
		t.Fatal(err)
	}
	o.CompactCode = true
	o.Optimization = optimization.Request{Profile: "shipping"}
	o.OptimizationReport = filepath.Join(o.OutputDir, "sites.json")
	run := func(overrides ...string) optimization.IROperationTotals {
		t.Helper()
		o.Optimization.Overrides = overrides
		r, err := Run(o)
		if err != nil {
			t.Fatal(err)
		}
		if r.IROps == nil || r.Functions != 2 || r.IROps.Variants != 1 || r.IROps.Before == 0 || r.IROps.Before-r.IROps.After != r.IROps.NetRemoved {
			t.Fatalf("expected one measured body among %d entries, got %+v", r.Functions, r.IROps)
		}
		var manifest optimization.Manifest
		var report codegen.OptimizationReport
		for path, dst := range map[string]any{
			filepath.Join(o.OutputDir, "optimization-manifest.json"): &manifest,
			o.OptimizationReport: &report,
		} {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err = json.Unmarshal(b, dst); err != nil {
				t.Fatal(err)
			}
		}
		if manifest.IROps == nil || report.IROps == nil || *manifest.IROps != *r.IROps || *report.IROps != *r.IROps {
			t.Fatalf("IR totals disagree: %+v %+v %+v", r.IROps, manifest.IROps, report.IROps)
		}
		return *r.IROps
	}
	base := run()
	if base.Before != 3 || base.NetRemoved != 0 {
		t.Fatalf("unexpected baseline edits: %+v", base)
	}
	// Boundaries triggers a discovery and a subsequent frozen emission.
	native := run("graph-state", "boundaries")
	o.Jobs = 3
	packed := run("graph-state", "boundaries", "packed-runs")
	if native.Before != base.Before || native.NetRemoved != 1 || native != packed {
		t.Fatalf("baseline %+v native %+v packed %+v", base, native, packed)
	}
}

func TestStateCascadeAtFinalEmission(t *testing.T) {
	o := presetFixture(t)
	image := make([]byte, 32768)
	// LDX #1, TXY, TYX. Replacing X and Y removes the need for
	// TYX, then TXY, then the original LDX.
	copy(image, []byte{0xa2, 1, 0, 0x9b, 0xbb, 0xa2, 2, 0, 0xa0, 3, 0, 0x60})
	if err := os.WriteFile(filepath.Join(o.ConfigDir, "bank00.cfg"), []byte("bank = 00\nfunc Start 8000 entry_mx:0,0\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(o.ROMPath, image, 0600); err != nil {
		t.Fatal(err)
	}
	o.CompactCode = true
	for _, tc := range []struct {
		names              []string
		net, erased, graph int
	}{
		{[]string{"live"}, 2, 1, 0},
		{[]string{"graph-state"}, 5, 3, 3},
		{[]string{"profit", "graph-state"}, 5, 3, 2},
		{[]string{"graph-state", "profit", "packed-runs"}, 5, 3, 2},
	} {
		names := tc.names
		o.Optimization = optimization.Request{Profile: "shipping", Overrides: names}
		r, err := Run(o)
		if err != nil {
			t.Fatal(err)
		}
		var m optimization.Manifest
		data, err := os.ReadFile(filepath.Join(o.OutputDir, "optimization-manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		if r.IROps == nil || r.IROps.NetRemoved != tc.net || m.Events["STATE_ERASE"] != tc.erased || m.Events["GRAPH_STATE"] != tc.graph {
			t.Fatalf("overrides %v, operations %+v, events %v", names, r.IROps, m.Events)
		}
	}
}
