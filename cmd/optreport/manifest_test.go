package main

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

func TestManifestGuards(t *testing.T) {
	r := codegen.OptimizationReport{Source: "s", Generated: "g"}
	m := optimization.Manifest{Version: 1, Source: "s", Generated: "g", Plan: optimization.Plan{Passes: []optimization.Pass{{Name: "algorithm-loops", Enabled: true}, {Name: "gathers", Enabled: true}, {Name: "graph-state", Enabled: true}}}}
	s := summary{Window: &window{}, Families: map[string]*cost{
		"algorithm-loops": {Linked: 1, Calls: calls{Entries: 1, Other: 1}},
		"GATHERS":         {Linked: 1, Calls: calls{Entries: 1, Zero: 1}},
	}}
	if err := s.annotate(m, r); err != nil {
		t.Fatal(err)
	}
	rows := s.Manifest.Passes
	if rows[0].Exercised == nil || !*rows[0].Exercised || rows[1].Exercised == nil || *rows[1].Exercised || rows[2].Exercised != nil {
		t.Fatal("incorrect guard attribution")
	}
	m.Generated = "different"
	if s.annotate(m, r) == nil {
		t.Fatal("accepted stale manifest")
	}
}

func TestIncompleteMeasurementIsUnknown(t *testing.T) {
	r := codegen.OptimizationReport{Source: "s", Generated: "g", Helpers: map[string]string{"missing": "algorithm-fill"}}
	m := optimization.Manifest{Version: 1, Source: "s", Generated: "g", Plan: optimization.Plan{Passes: []optimization.Pass{{Name: "algorithm-fill", Enabled: true}}}}
	s := summary{Unlinked: []string{"missing"}, Window: &window{}, Families: map[string]*cost{"algorithm-fill": {Linked: 1, Calls: calls{Entries: 1, Zero: 1}}}}
	if err := s.annotate(m, r); err != nil || s.Manifest.Passes[0].Exercised != nil {
		t.Fatalf("incomplete evidence: %v", err)
	}
	s.Families["algorithm-fill"].Calls = calls{Entries: 1, One: 1}
	if err := s.annotate(m, r); err != nil || s.Manifest.Passes[0].Exercised == nil || !*s.Manifest.Passes[0].Exercised {
		t.Fatalf("ignored successful return: %v", err)
	}
}

func TestIROperationsStaticAndBaseline(t *testing.T) {
	counts := optimization.IROperationTotals{Variants: 5, Before: 19, After: 13, NetRemoved: 6}
	report := codegen.OptimizationReport{Source: "s", Generated: "g", IROps: &counts}
	s := summary{}
	if _, _, err := s.census(report); err != nil || s.IROps == nil || *s.IROps != counts {
		t.Fatalf("missing static IR counts: %+v %v", s.IROps, err)
	}
	old := summary{IROps: &optimization.IROperationTotals{Variants: 6, Before: 22, After: 19, NetRemoved: 3}}
	if err := s.compare(old); err != nil {
		t.Fatal(err)
	}
	want := optimization.IROperationTotals{Variants: -1, Before: -3, After: -6, NetRemoved: 3}
	if d := s.Difference.IROps; d == nil || *d != want {
		t.Fatalf("expected signed current-minus-baseline counts, got %+v", d)
	}
	if err := s.compare(summary{}); err != nil || s.Difference.IROps != nil {
		t.Fatalf("inferred a zero measurement from an older summary: %+v %v", s.Difference, err)
	}
	manifest := optimization.Manifest{Version: 1, Source: "s", Generated: "g", IROps: old.IROps}
	if err := s.annotate(manifest, report); err == nil {
		t.Fatal("different IR counts attached to the same generated code")
	}
	report.IROps = nil
	s = summary{}
	if err := s.annotate(manifest, report); err != nil || s.IROps == nil || *s.IROps != *old.IROps {
		t.Fatalf("missing manifest evidence for an older report: %+v %v", s.IROps, err)
	}
}
