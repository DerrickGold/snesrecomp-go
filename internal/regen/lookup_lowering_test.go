package regen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

func TestLookupLoweringPlacement(t *testing.T) {
	dir := t.TempDir()
	write := func(file string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	image := make([]byte, 0x8000)
	// Save P, set DB from a two-byte literal, load a masked indirect
	// index and spill a pointer for a second fetch. Restore DB and P.
	copy(image[0x100:], []byte{0x08, 0xc2, 0x30, 0xf4, 0x7e, 0x2a, 0xab,
		0xa0, 16, 0, 0xb1, 0x68, 0x29, 0x7f, 0, 0xa8, 0xb9, 0x10, 0x22,
		0x85, 0x24, 0xb1, 0x24, 0xab, 0x28, 0x60})
	write("image.sfc", image)
	write("bank00.cfg", []byte("bank = 00\nfunc Table 8100 entry_mx:0,0\n"))
	write("compact-code.json", []byte(`"shipping"`))
	var shared string
	for _, packed := range []bool{false, true} {
		if packed {
			write("compact-hot-pcs.txt", []byte("008000\n"))
		}
		for _, flag := range []string{"region-traversal", "region-lookups", "region-memory"} {
			o := Options{ConfigDir: dir, ROMPath: filepath.Join(dir, "image.sfc"), OutputDir: t.TempDir(), CompactCode: true, AllowStubs: true,
				ExperimentalPackedFlow: packed, ExperimentalSemanticIR: "gathers,graph-state," + flag, LoopRegionReport: filepath.Join(dir, "loops.json")}
			if _, err := Run(o); err != nil {
				t.Fatal(err)
			}
			report, err := os.ReadFile(o.LoopRegionReport)
			if err != nil {
				t.Fatal(err)
			}
			var g regions.Graph
			if err := json.Unmarshal(report, &g); err != nil {
				t.Fatal(err)
			}
			if len(g.Lookups) != 1 {
				t.Fatalf("missing candidate: %+v", g.Lookups)
			}
			source, err := os.ReadFile(filepath.Join(o.OutputDir, "compact_v2.c"))
			if err != nil {
				t.Fatal(err)
			}
			if flag == "region-traversal" {
				if len(g.LoweredLookups) != 0 || bytes.Contains(source, []byte("sr_compact_lookup_chain_")) {
					t.Fatal("implicit enable")
				}
				continue
			}
			if len(g.LoweredLookups) != 1 || g.LoweredLookups[0].Helper == "" {
				t.Fatalf("missing helper: %+v", g.LoweredLookups)
			}
			name := g.LoweredLookups[0].Helper
			if !bytes.Contains(source, []byte("int "+name+"(CpuState *cpu) {")) {
				t.Fatal("referenced helper definition was discarded")
			}
			if shared != "" && shared != name {
				t.Fatal("packing altered the helper body")
			}
			shared = name
		}
	}
}

func TestMemoryLoopPlacement(t *testing.T) {
	dir := t.TempDir()
	write := func(file string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// With P saved, scatter each word to two arrays and conditionally
	// change its sign bit. Include one absolute-long WRAM store.
	image := make([]byte, 0x8000)
	copy(image[0x100:], []byte{
		0x08, 0xa2, 0, 0, // PHP, LDX #0
		0xbd, 0x00, 0x90, // LDA $9000,X
		0x10, 3, 0x49, 0, 0x80, // BPL skip, EOR #$8000
		0x9f, 0, 0x40, 0x7f, 0x9d, 0, 4, // STA $7f4000,X and STA $0400,X
		0xe8, 0xe8, 0xe0, 0x20, 0, 0xd0, 0xea, // INX twice, CPX #32, BNE
		0x28, 0x60,
	})
	write("image.sfc", image)
	write("bank00.cfg", []byte("bank = 00\nfunc Scatter 8100 entry_mx:0,0\n"))
	write("compact-code.json", []byte(`"shipping"`))
	var shared string
	for _, packed := range []bool{false, true} {
		if packed {
			write("compact-hot-pcs.txt", []byte("008000\n"))
		}
		for _, flag := range []string{"region-lookups", "region-memory", "graph-state,region-memory"} {
			o := Options{ConfigDir: dir, ROMPath: filepath.Join(dir, "image.sfc"), OutputDir: t.TempDir(), CompactCode: true, AllowStubs: true, ExperimentalPackedFlow: packed, ExperimentalSemanticIR: flag, LoopRegionReport: filepath.Join(dir, "loops.json")}
			if _, err := Run(o); err != nil {
				t.Fatal(err)
			}
			report, err := os.ReadFile(o.LoopRegionReport)
			if err != nil {
				t.Fatal(err)
			}
			var g regions.Graph
			if err := json.Unmarshal(report, &g); err != nil {
				t.Fatal(err)
			}
			if flag == "region-lookups" {
				for _, p := range g.State {
					if p.Memory != nil {
						t.Fatal("memory loops enabled implicitly")
					}
				}
				continue
			}
			var found *regions.StatePlan
			for _, p := range g.State {
				if p.Memory != nil {
					found = p
				}
			}
			if found == nil || found.PDepth != 1 || len(found.Blocks) != 3 || found.Memory.Stores != 2 || found.Helper == "" || found.Traversal.Index == nil || found.Traversal.Index.Max != 30 {
				t.Fatalf("packed=%v flag=%s plan=%+v loops=%+v", packed, flag, found, g.Loops)
			}
			source, err := os.ReadFile(filepath.Join(o.OutputDir, "compact_v2.c"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(source, []byte("int "+found.Helper+"(CpuState *cpu, uint16 entry_s) {")) {
				t.Fatal("memory helper dropped")
			}
			if flag == "region-memory" {
				if shared != "" && shared != found.Helper {
					t.Fatal("packing changed memory semantics")
				}
				shared = found.Helper
			}
		}
	}
}
