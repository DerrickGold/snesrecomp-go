package regen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
)

func TestOptimizationReport(t *testing.T) {
	dir := t.TempDir()
	image := make([]byte, 0x8000)
	copy(image[0x7fea:], []byte{0, 0x80})
	body := []byte{0xe2, 0x30, 0x9c, 0x12, 0x43, 0x9c, 0x13, 0x43}
	for i := byte(0); i < 4; i++ {
		body = append(body, 0xa5, 0x20+i, 0x8d, 0x0d, 0x21)
	}
	body = append(body, 0x9c, 0x09, 0x42, 0x9c, 0x09, 0x42, 0x9c, 0x0b, 0x42, 0x40)
	copy(image, body)
	body[len(body)-1] = 0x60
	copy(image[0x100:], body)
	for file, data := range map[string][]byte{
		"fixture.sfc": image, "compact-code.json": []byte(`"shipping"`),
		"bank00.cfg": []byte("bank = 00\nauto_vectors\nfunc Other 8100\n"),
	} {
		if err := os.WriteFile(filepath.Join(dir, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(dir, "proof.json")
	const basic = "interrupt-dma,interrupt-registers,ppu-writes"
	o := Options{ROMPath: filepath.Join(dir, "fixture.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"),
		CompactCode: true, ExperimentalSemanticIR: basic, ExperimentalPackedFlow: true, AllowStubs: true, Jobs: 1}
	gen := func() ([]byte, []byte) {
		t.Helper()
		if _, err := Run(o); err != nil {
			t.Fatal(err)
		}
		var source []byte
		for _, name := range []string{"compact_v2.h", "compact_v2.c", "bank00_v2.c"} {
			b, err := os.ReadFile(filepath.Join(o.OutputDir, name))
			if err != nil {
				t.Fatal(err)
			}
			source = append(source, b...)
		}
		if o.OptimizationReport == "" {
			return source, nil
		}
		b, err := os.ReadFile(o.OptimizationReport)
		if err != nil {
			t.Fatal(err)
		}
		return source, b
	}
	before, _ := gen()
	o.OptimizationReport = file
	after, _ := gen()
	if !bytes.Equal(before, after) {
		t.Fatal("reporting perturbed emission")
	}
	o.ExperimentalSemanticIR = basic + ",shared-proofs"
	source, data := gen()
	o.Jobs = 3
	o.ExperimentalSemanticIR = "shared-proofs,ppu-writes,interrupt-registers,interrupt-dma"
	again, repeated := gen()
	if !bytes.Equal(source, again) || !bytes.Equal(data, repeated) {
		t.Fatal("non-deterministic report or source")
	}
	var report codegen.OptimizationReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	for _, pass := range []string{"IRQ_DMA", "IRQ_REGISTERS", "PPU_WRITES", "SHARED_WRITE_GUARD", "SHARED_SOURCE_BOUNDS"} {
		if len(report.Sites[pass]) == 0 {
			t.Errorf("missing %s", pass)
		}
	}
	var merged, unsafe, outside bool
	for _, d := range report.Decisions {
		switch d.Outcome {
		case "selected":
			if d.Pass == "WRITE_PROOF" && d.GuardsSaved == 2 && d.SourceChecks == 4 && d.Bounds == 1 && report.Helpers[d.Helper] == "SHARED_PROOF" && bytes.Contains(source, []byte("int "+d.Helper+"(")) {
				merged = true
			}
		case "unsafe_port_or_address":
			unsafe = true
		case "outside_interrupt_graph":
			outside = true
		}
	}
	if !merged || !unsafe || !outside {
		t.Fatalf("proof=%t trigger=%t non-IRQ=%t, %.850s", merged, unsafe, outside, data)
	}
}

func TestOptimizationReportDiagnostic(t *testing.T) {
	o := presetFixture(t)
	o.CompactCode = true
	o.Optimization.Manifest = filepath.Join(o.ConfigDir, "passes.json")
	before, err := Run(o)
	if err != nil {
		t.Fatal(err)
	}
	o.OptimizationReport = filepath.Join(o.ConfigDir, "sites.json")
	after, err := Run(o)
	if err != nil {
		t.Fatal(err)
	}
	if before.GeneratedSHA256 == "" || before.GeneratedSHA256 != after.GeneratedSHA256 || before.SemanticSourceSHA256 != after.SemanticSourceSHA256 {
		t.Fatal("collecting the diagnostic report changed code generation")
	}
	data, err := os.ReadFile(o.OptimizationReport)
	if err != nil {
		t.Fatal(err)
	}
	var out regenerationCoverage
	if err = json.Unmarshal(data, &out); err != nil || out.Generated != before.GeneratedSHA256 || out.Source != before.SemanticSourceSHA256 {
		t.Fatalf("unmatched report: %v", err)
	}
	raw, err := os.ReadFile(o.Optimization.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	var m struct{ Profile string }
	if err = json.Unmarshal(raw, &m); err != nil || m.Profile == "" || m.Profile == "shipping" {
		t.Fatalf("unexpected profile %q: %v", m.Profile, err)
	}
	o.OnlyBanks = map[byte]struct{}{0: {}}
	if _, err = Run(o); err == nil {
		t.Fatal("allowed partial regeneration")
	}
	o.OnlyBanks = nil
	o.CompactCode = false
	if _, err = Run(o); err == nil {
		t.Fatal("allowed noncompact generation")
	}
}

func TestSharedBankReferences(t *testing.T) {
	const shared = "sr_compact_op_bed83298398a818f79358274"
	const local = "sr_compact_script_call_01e409f505e89fb0d5548355"
	files := map[string]string{
		"compact_v2.c":       shared + " " + local,
		"bank01_part00_v2.c": shared + " " + shared + " " + local + " " + local,
		"bank00_v2.c":        shared,
		"bank01_v2.h":        shared,
		"bank02_v2.c":        "prefix" + shared + " " + local + "a",
		"bank03_v2.c":        shared + " " + local,
	}
	// The fourth bank was not selected for final output.
	names := []string{"bank01_part00_v2.c", "bank00_v2.c", "compact_v2.c", "bank01_v2.h", "bank02_v2.c"}
	refs := sharedBankReferences(names, files)
	if len(refs) != 1 || len(refs[shared]) != 2 || refs[shared][0] != "bank00_v2.c" || refs[shared][1] != "bank01_part00_v2.c" {
		t.Fatalf("unexpected shared references %v", refs)
	}
}

// A legacy pass request can imply the same prerequisites as a -f switch.
// Adding an unrelated pass must not make those prerequisites appear new.
func TestReportSemanticClosure(t *testing.T) {
	o := presetFixture(t)
	o.CompactCode = true
	o.ExperimentalDirectRoutes = true
	o.OptimizationReport = filepath.Join(o.ConfigDir, "sites.json")
	if err := os.WriteFile(filepath.Join(o.ConfigDir, "compact-code.json"), []byte(`"shipping"`), 0600); err != nil {
		t.Fatal(err)
	}
	read := func(flags string, overrides ...string) []string {
		t.Helper()
		o.ExperimentalSemanticIR = flags
		o.Optimization.Overrides = overrides
		if _, err := Run(o); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(o.OptimizationReport)
		if err != nil {
			t.Fatal(err)
		}
		var r codegen.OptimizationReport
		if err := json.Unmarshal(data, &r); err != nil {
			t.Fatal(err)
		}
		return r.Enabled
	}
	base := read("shared-calls")
	if !slices.Contains(base, "share-call-exits") || !slices.Contains(base, "proofs") {
		t.Fatalf("legacy prerequisites missing: %v", base)
	}
	mixed := read("shared-calls", "ipl-streams")
	explicit := read("ipl-streams,shared-calls")
	if !slices.Equal(mixed, explicit) || !slices.Contains(mixed, "algorithm-ir") {
		t.Fatalf("different semantic closures: %v vs %v", mixed, explicit)
	}
	got := slices.DeleteFunc(mixed, func(pass string) bool { return pass == "ipl-streams" || pass == "algorithm-ir" })
	if !slices.Equal(got, base) {
		t.Fatalf("unrelated pass changed the report: %v vs %v", got, base)
	}
	disabled := read("shared-calls", "no-share-call-exits")
	if slices.Contains(disabled, "share-call-exits") || slices.Contains(disabled, "shared-calls") {
		t.Fatalf("disabled pass reported: %v", disabled)
	}
}
