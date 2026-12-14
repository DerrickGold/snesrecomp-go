package regen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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
