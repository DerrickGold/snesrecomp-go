package regen

import (
	"encoding/json"
	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func presetFixture(t *testing.T) Options {
	t.Helper()
	dir := t.TempDir()
	o := Options{ROMPath: filepath.Join(dir, "game.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"), AllowStubs: true, Jobs: 1}
	image := make([]byte, 32768)
	copy(image, []byte{0xa9, 0x21, 0xa9, 0, 0xa2, 3, 0xca, 0xd0, 0xfd, 0x60})
	if err := os.WriteFile(o.ROMPath, image, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bank00.cfg"), []byte("bank = 00\nfunc Start 8000 entry_mx:1,1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return o
}

func TestPresetOutputCompatibility(t *testing.T) {
	o := presetFixture(t)
	path := filepath.Join(o.OutputDir, "optimization-manifest.json")
	if _, err := Run(o); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("new legacy sidecar: %v", err)
	}
	o.Optimization.Manifest = path
	generate := func() optimization.Manifest {
		t.Helper()
		r, err := Run(o)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var m optimization.Manifest
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		if len(m.Generated) != 64 || m.Generated != r.GeneratedSHA256 || m.Source != r.SemanticSourceSHA256 {
			t.Fatal("manifest not bound to outputs")
		}
		for _, row := range m.Passes {
			if row.Exercised != nil {
				t.Fatalf("inferred execution for %+v", row)
			}
		}
		return m
	}
	legacy := generate()
	o.Optimization = optimization.Request{Level: "O0"}
	if m := generate(); m.Generated != legacy.Generated || m.Compact {
		t.Fatal("O0 changed legacy default")
	}
	o.Optimization.Level = "O2"
	m := generate()
	if m.Compact || m.Profile != "diagnostic" || m.Generated == legacy.Generated {
		t.Fatal("unexpected ordinary preset")
	}
	var skipped, removed bool
	for _, row := range m.Passes {
		if row.Name == "graph-state" {
			skipped = !row.Enabled && row.Skipped != ""
		}
		if row.Name == "dead-nz" {
			removed = row.StaticCount != nil && *row.StaticCount > 0
		}
	}
	if !removed || !skipped {
		t.Fatalf("missing measurements: %+v", m)
	}
	o.CompactCode = true
	o.Optimization = optimization.Request{Profile: "shipping"}
	control := generate()
	for _, level := range []string{"O0", "O1", "Os"} {
		o.Optimization.Level = level
		if got := generate(); got.Generated != control.Generated {
			t.Fatalf("%s changed compact baseline", level)
		}
	}
	o.Optimization = optimization.Request{Level: "O3", Profile: "shipping", Overrides: []string{"no-algorithm-loops", "no-region-state", "no-graph-state", "no-promote-state"}}
	if m := generate(); m.Generated != control.Generated {
		t.Fatal("disabled graph transformations still changed output")
	}
	o.Optimization = optimization.Request{Level: "Oz", Profile: "shipping"}
	z := generate()
	if z.Generated == control.Generated {
		t.Fatal("Oz did not enable records")
	}
	o.Optimization.Overrides = []string{"no-packed-runs"}
	if m := generate(); m.Generated != control.Generated {
		t.Fatal("packed backend remained enabled")
	}
	o.Optimization = optimization.Request{}
	if m := generate(); m.Level != "legacy" {
		t.Fatal("left a stale automatic manifest")
	}
}

func TestPresetSafeguards(t *testing.T) {
	o := presetFixture(t)
	for _, r := range []optimization.Request{
		{Level: "O2", Profile: "shipping"}, {Profile: "production"}, {Manifest: o.ROMPath}, {Manifest: filepath.Join(o.OutputDir, "dispatch_v2.c")},
	} {
		o.Optimization = r
		if _, err := Run(o); err == nil {
			t.Errorf("accepted %+v", r)
		}
	}
	o.OnlyBanks = map[byte]struct{}{0: {}}
	o.Optimization = optimization.Request{Level: "Os"}
	if _, err := Run(o); err == nil || !strings.Contains(err.Error(), "full regeneration") {
		t.Fatalf("partial compact preset: %v", err)
	}
	o.OnlyBanks = nil
	o.CompactCode = true
	o.Optimization = optimization.Request{Profile: "diagnostic"}
	if err := os.WriteFile(filepath.Join(o.ConfigDir, "compact-code.json"), []byte("\"shipping\""), 0600); err != nil {
		t.Fatal(err)
	}
	p, _, err := resolveOptimizations(&o)
	if err != nil || p.Profile != "diagnostic" || o.compactShipping || o.ShipHooks {
		t.Fatalf("diagnostic override failed: %v %+v", err, p)
	}
}

func TestLegacyPackedFlagsDoNotStartPacking(t *testing.T) {
	o := presetFixture(t)
	o.CompactCode = true
	o.ExperimentalPackedFlow = true
	o.Optimization.Profile = "shipping"
	p, hot, err := resolveOptimizations(&o)
	if err != nil || hot != nil || p.Enabled["packed-runs"] {
		t.Fatalf("legacy packed setting changed backend %v: %+v", err, p)
	}
}

func TestLongWRAMOverride(t *testing.T) {
	o := presetFixture(t)
	image := make([]byte, 32768)
	copy(image, []byte{0xaf, 0x00, 0x30, 0x7e, 0x60})
	if err := os.WriteFile(o.ROMPath, image, 0600); err != nil {
		t.Fatal(err)
	}
	o.Optimization = optimization.Request{Level: "Os", Profile: "shipping"}
	on, err := Run(o)
	if err != nil || on.DirectWRAMTransfers == 0 {
		t.Fatalf("no direct transfer: %v", err)
	}
	o.Optimization.Overrides = []string{"no-direct-wram"}
	off, err := Run(o)
	if err != nil || off.DirectWRAMTransfers != 0 || off.GeneratedSHA256 == on.GeneratedSHA256 {
		t.Fatalf("ignored -fno-direct-wram: %v", err)
	}
}

func TestPartialOptimizationManifest(t *testing.T) {
	o := presetFixture(t)
	o.Optimization.Level = "O1"
	if _, err := Run(o); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(o.OutputDir, "optimization-manifest.json")
	full, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	o.Optimization.Level = "O0"
	o.OnlyBanks = map[byte]struct{}{0: {}}
	if _, err := Run(o); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(full) != string(after) {
		t.Fatal("partial run replaced full manifest")
	}
	o.Optimization.Manifest = filepath.Join(o.OutputDir, "bank.json")
	if _, err := Run(o); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(o.Optimization.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	var m optimization.Manifest
	if err := json.Unmarshal(b, &m); err != nil || len(m.Banks) != 1 || m.Banks[0] != "00" {
		t.Fatalf("missing bank scope: %s", b)
	}
}

func TestOverridesDoNotEatLegacyValidation(t *testing.T) {
	for _, setting := range []string{"direct-routes", "packed-flow", "packed-narrow", "packed-literals", "packed-families"} {
		o := presetFixture(t)
		o.CompactCode = true
		*o.optimizationSwitches()[setting] = true
		o.Optimization = optimization.Request{Level: "O1", Overrides: []string{"no-dead-nz"}}
		if _, err := Run(o); err == nil || !strings.Contains(err.Error(), "--experimental-"+setting) {
			t.Errorf("ignored legacy %s: %v", setting, err)
		}
	}
}

func TestPromotionReportsRequireSeparatePaths(t *testing.T) {
	o := presetFixture(t)
	o.Optimization.Level = "O2"
	o.PromotedReport = filepath.Join(o.OutputDir, "reports", "detail.json")
	o.ProgramReport = o.PromotedReport
	if _, err := Run(o); err == nil || !strings.Contains(err.Error(), "own output path") {
		t.Fatalf("accepted colliding reports: %v", err)
	}
	o.ProgramReport = o.ROMPath
	if _, err := Run(o); err == nil || !strings.Contains(err.Error(), "own output path") {
		t.Fatalf("accepted report over ROM: %v", err)
	}
}
