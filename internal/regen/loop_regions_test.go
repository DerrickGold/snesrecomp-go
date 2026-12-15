package regen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

func TestLoopRegionReport(t *testing.T) {
	dir := t.TempDir()
	image := make([]byte, 0x8000)
	// A conditional loop calls a child which calls another routine. The
	// width change also exercises a multi-instruction lowered block.
	copy(image, []byte{0xc2, 0x30, 0xaa, 0x20, 0, 0x81, 0xca, 0xd0, 0xf7, 0x60})
	copy(image[0x100:], []byte{0x20, 0, 0x82, 0x60})
	copy(image[0x200:], []byte{0x18, 0xe8, 0x8a, 0x60})
	write := func(name string, content []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("image.sfc", image)
	write("bank00.cfg", []byte("bank = 00\nfunc Root 8000 entry_mx:0,0\nfunc Child 8100 entry_mx:0,0\nfunc Nested 8200 entry_mx:0,0\n"))
	write("compact-code.json", []byte(`"shipping"`))
	o := Options{ConfigDir: dir, OutputDir: filepath.Join(dir, "out"), ROMPath: filepath.Join(dir, "image.sfc"), AllowStubs: true, Jobs: 1}
	report := filepath.Join(dir, "loops.json")
	run := func() ([]byte, []byte) {
		t.Helper()
		r, err := Run(o)
		if err != nil {
			t.Fatal(err)
		}
		var output bytes.Buffer
		files, err := os.ReadDir(o.OutputDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if !strings.HasSuffix(f.Name(), ".c") && !strings.HasSuffix(f.Name(), ".h") {
				continue
			}
			body, err := os.ReadFile(filepath.Join(o.OutputDir, f.Name()))
			if err != nil {
				t.Fatal(err)
			}
			output.Write(body)
		}
		if o.LoopRegionReport == "" {
			return output.Bytes(), nil
		}
		body, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}
		var g regions.Graph
		if err := json.Unmarshal(body, &g); err != nil {
			t.Fatal(err)
		}
		if g.SemanticSourceSHA256 == "" || g.SemanticSourceSHA256 != r.SemanticSourceSHA256 || g.Stats.CallingLoops == 0 || g.Stats.Matched < 2 {
			t.Fatalf("unexpected loop graph: %+v", g.Stats)
		}
		return output.Bytes(), body
	}
	var original []regions.Loop
	for _, path := range []string{"native", "compact", "packed"} {
		if path != "native" {
			o.CompactCode = true
			o.ExperimentalDirectRoutes = true
			o.ExperimentalSemanticIR = "fusion,summaries,calls,nested,loops,proofs,shared-proofs"
			o.OptimizationReport = filepath.Join(dir, "optimization.json")
		}
		if path == "packed" {
			write("compact-hot-pcs.txt", []byte("008300\n"))
			o.ExperimentalPackedFlow = true
		}
		o.Jobs = 1
		o.LoopRegionReport = ""
		baseline, _ := run()
		o.LoopRegionReport = report
		source, report1 := run()
		o.Jobs = 3
		again, report2 := run()
		if !bytes.Equal(baseline, source) || !bytes.Equal(source, again) || !bytes.Equal(report1, report2) {
			t.Fatalf("%s: report perturbed code generation or is not deterministic", path)
		}
		var g regions.Graph
		if err := json.Unmarshal(report1, &g); err != nil {
			t.Fatal(err)
		}
		if original == nil {
			original = g.Loops
		}
		if !reflect.DeepEqual(g.Loops, original) {
			t.Fatalf("%s: selection changed loop membership", path)
		}
	}
	o.OnlyBanks = map[byte]struct{}{0: {}}
	if _, err := Run(o); err == nil || !strings.Contains(err.Error(), "--loop-region-report") {
		t.Fatal(err)
	}
	o.OnlyBanks = nil
	o.OptimizationReport = report
	if _, err := Run(o); err == nil || !strings.Contains(err.Error(), "--loop-region-report") {
		t.Fatal(err)
	}
}

func TestRegionStateEmission(t *testing.T) {
	dir := t.TempDir()
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	rom := make([]byte, 0x8000)
	copy(rom, []byte{0x18, 0x20, 0, 0x81, 0xca, 0xd0, 0xf9, 0x60})
	copy(rom[0x100:], []byte{0x20, 0, 0x82, 0x60})
	copy(rom[0x200:], []byte{0x38, 0x8a, 0x60})
	write("image.sfc", rom)
	write("bank00.cfg", []byte("bank = 00\nfunc Root 8000 entry_mx:0,0\nfunc Child 8100 entry_mx:0,0\nfunc Nested 8200 entry_mx:0,0\n"))
	write("compact-code.json", []byte(`"shipping"`))
	o := Options{ConfigDir: dir, ROMPath: filepath.Join(dir, "image.sfc"), OutputDir: filepath.Join(dir, "out"), AllowStubs: true, CompactCode: true, ExperimentalSemanticIR: "region-state"}
	run := func() string {
		t.Helper()
		r, err := Run(o)
		if err != nil {
			t.Fatal(err)
		}
		return r.SemanticSourceSHA256
	}
	var name string
	for _, packed := range []bool{false, true} {
		if packed {
			write("compact-hot-pcs.txt", []byte("008300\n"))
			o.ExperimentalDirectRoutes = true
			o.ExperimentalPackedFlow = true
			o.ExperimentalSemanticIR = "region-state,fusion,summaries,calls,nested,loops,proofs,entries,shared-proofs"
		}
		o.Jobs = 1
		o.LoopRegionReport = ""
		h := run()
		o.Jobs = 4
		o.LoopRegionReport = filepath.Join(dir, "loop.json")
		if run() != h {
			t.Fatal("report or concurrency changed output")
		}
		read := func(f string) []byte {
			t.Helper()
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			return data
		}
		var g regions.Graph
		if err := json.Unmarshal(read(o.LoopRegionReport), &g); err != nil {
			t.Fatal(err)
		}
		if len(g.State) != 1 || g.State[0].Helper == "" || g.State[0].MaxDepth != 2 || g.State[0].CrossBlockWrites == 0 {
			t.Fatalf("packed %t, plan %+v", packed, g.State)
		}
		p := g.State[0]
		if name != "" && p.Helper != name {
			t.Fatal("changed lowering across backends")
		}
		name = p.Helper
		if !bytes.Contains(read(filepath.Join(o.OutputDir, "compact_v2.c")), []byte("int "+name+"(")) {
			t.Fatal("missing definition")
		}
		banks, _ := filepath.Glob(filepath.Join(o.OutputDir, "bank*.c"))
		calls := 0
		for _, f := range banks {
			calls += bytes.Count(read(f), []byte(name+"(cpu, _entry_s)"))
		}
		if calls != 1 {
			t.Fatalf("expected one active guard, got %d", calls)
		}
	}
}

// A call-free loop exercises both the ordinary dead definition and the
// optional private state path. The public jump destinations must survive.
func TestGraphStateEmission(t *testing.T) {
	dir := t.TempDir()
	put := func(file string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	rom := make([]byte, 0x8000)
	// CLC, SEC, INY, DEX, BNE $8000, RTS. Only SEC's carry can escape.
	copy(rom, []byte{0x18, 0x38, 0xc8, 0xca, 0xd0, 0xfa, 0x60})
	put("image.sfc", rom)
	put("bank00.cfg", []byte("bank = 00\nfunc Root 8000 entry_mx:0,0\n"))
	put("compact-code.json", []byte(`"shipping"`))
	o := Options{ConfigDir: dir, ROMPath: filepath.Join(dir, "image.sfc"), OutputDir: filepath.Join(dir, "out"), CompactCode: true, AllowStubs: true, Jobs: 2}
	symbols := map[string]string{}
	for _, packed := range []bool{false, true} {
		if packed {
			put("compact-hot-pcs.txt", []byte("008300\n"))
			o.ExperimentalPackedFlow = true
			o.ExperimentalDirectRoutes = true
		}
		for _, names := range []string{"graph-state", "region-state,graph-state", "graph-state,region-addresses", "graph-state,region-exits"} {
			o.ExperimentalSemanticIR = names
			o.LoopRegionReport = filepath.Join(dir, "graph.json")
			report, err := Run(o)
			if err != nil {
				t.Fatal(err)
			}
			read := func(file string) []byte {
				t.Helper()
				data, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			var g regions.Graph
			if err := json.Unmarshal(read(o.LoopRegionReport), &g); err != nil {
				t.Fatal(err)
			}
			if len(g.Nodes) != 2 || g.Nodes[0].State == nil || g.Nodes[0].State.Removed != 2 || g.Nodes[0].State.Erased != 1 {
				t.Fatalf("%s packed %v facts %+v", names, packed, g.Nodes)
			}
			if names == "graph-state" {
				if len(g.State) != 0 || len(g.Segments) != 0 {
					t.Fatal("ordinary graph mode cloned code")
				}
			} else {
				if len(g.Loops) != 1 || g.Loops[0].Check == nil || g.Loops[0].Check.Result != "no-call" || len(g.State) != 1 || g.Segments["loop"] != 1 {
					t.Fatalf("lost local loop %+v %+v", g.Loops, g.Segments)
				}
				p := g.State[0]
				withRecovery := strings.Contains(names, "region-exits")
				if withRecovery {
					src := read(filepath.Join(o.OutputDir, "compact_v2.c"))
					if bytes.Count(src, []byte("NOINLINE int sr_compact_region_gate_")) != 1 {
						t.Fatal("region lost its shared gate during support pruning")
					}
				}
				if (p.Recovery != nil) != withRecovery {
					t.Fatal("wrong recovery plan", names)
				}
				withAddresses := withRecovery || strings.Contains(names, "region-addresses")
				if (p.Addresses != nil) != withAddresses || withAddresses && !p.Addresses.IndependentPB {
					t.Fatalf("unexpected address proof for %s: %+v", names, p.Addresses)
				}
				symbol := symbols[names]
				if p.Helper == "" || p.Kind != "loop" || len(p.Exits) != 1 || p.Exits[0].Key.Address != 0x8006 || symbol != "" && symbol != p.Helper {
					t.Fatal(p)
				}
				symbol = p.Helper
				symbols[names] = symbol
				if !bytes.Contains(read(filepath.Join(o.OutputDir, "compact_v2.c")), []byte("int "+symbol+"(")) {
					t.Fatal("no definition")
				}
				files, _ := filepath.Glob(filepath.Join(o.OutputDir, "bank*.c"))
				n := 0
				for _, file := range files {
					n += bytes.Count(read(file), []byte(symbol+"(cpu, _entry_s)"))
				}
				if n != 1 {
					t.Fatalf("expected an emitted guard, got %d", n)
				}
			}
			o.LoopRegionReport = ""
			again, err := Run(o)
			if err != nil || again.SemanticSourceSHA256 != report.SemanticSourceSHA256 {
				t.Fatalf("diagnostics changed output %v", err)
			}
		}
	}
}
