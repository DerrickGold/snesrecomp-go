package regen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

func TestAlgorithmReportAndPlacement(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	image := make([]byte, 0x8000)
	// A pair of calls passing bytes through the hardware multiplier. The
	// callee restores M and X before returning with a word in A.
	copy(image[0x100:], []byte{0x20, 0x20, 0x81, 0x20, 0x20, 0x81, 0x60})
	copy(image[0x120:], []byte{0xe2, 0x30, 0xa5, 0x02, 0x8f, 0x02, 0x42, 0, 0xa5, 0x03, 0x8f, 0x03, 0x42, 0, 0xc2, 0x30, 0xaf, 0x16, 0x42, 0, 0x85, 0x04, 0x60})
	write("image.sfc", image)
	write("bank00.cfg", []byte("bank = 00\nfunc Pair 8100 entry_mx:0,0\nfunc Scale 8120 entry_mx:0,0\n"))
	write("compact-code.json", []byte(`"shipping"`))
	var helper string
	for _, packed := range []bool{false, true} {
		if packed {
			write("compact-hot-pcs.txt", []byte("008000\n"))
		}
		var control []byte
		for _, flag := range []string{"graph-state,region-memory", "graph-state,region-memory,algorithm-ir", "algorithm-loops"} {
			o := Options{ConfigDir: dir, ROMPath: filepath.Join(dir, "image.sfc"), OutputDir: t.TempDir(), CompactCode: true, AllowStubs: true, ExperimentalPackedFlow: packed, ExperimentalSemanticIR: flag, LoopRegionReport: filepath.Join(dir, "loops.json")}
			if _, err := Run(o); err != nil {
				t.Fatal(err)
			}
			file := func(path string) []byte {
				t.Helper()
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			var g regions.Graph
			if err := json.Unmarshal(file(o.LoopRegionReport), &g); err != nil {
				t.Fatal(err)
			}
			source := file(filepath.Join(o.OutputDir, "compact_v2.c"))
			if control == nil {
				control = source
				if g.Algorithms != nil {
					t.Fatal("implicit lift")
				}
				continue
			}
			if g.Algorithms == nil || len(g.Algorithms.Functions) < 2 {
				t.Fatal("no analysis")
			}
			if flag != "algorithm-loops" {
				if !bytes.Equal(control, source) {
					t.Fatal("report changed source")
				}
				continue
			}
			current := ""
			for _, p := range g.State {
				if p.Algorithm != nil && p.Algorithm.Repeated && p.Algorithm.Products {
					current = p.Helper
				}
			}
			if current == "" || !bytes.Contains(source, []byte("int "+current+"(CpuState *cpu, uint16 entry_s) {")) || !bytes.Contains(source, []byte("sr_commit_multiply(")) {
				t.Fatalf("lost helper %q (packed=%v)", current, packed)
			}
			if helper != "" && helper != current {
				t.Fatal("different plans after packing")
			}
			helper = current
		}
	}
}

func TestScatterSupportReference(t *testing.T) {
	const name = "sr_compact_scatter_0123456789abcdefabcdefab"
	if compactSupportReference.FindString("if ("+name+"(cpu, _entry_s))") != name {
		t.Fatal("scatter definition would be stripped")
	}
}

// Four mirrored-bank command slots share an exit which restores a saved Y.
// A dynamic return materializes the next PC with AND, STA, PEI and RTS.
func TestAlgorithmDispatchPlacement(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	image := make([]byte, 0x8000)
	copy(image[0x101:], []byte{0xa5, 0x08, 0xf0, 0x3b, 0x4c, 0x48, 0x81})
	for _, n := range []int{0x111, 0x121, 0x131} {
		copy(image[n:], []byte{0xe8, 0x4c, 0x48, 0x81})
	}
	copy(image[0x140:], []byte{0x7a, 0x60})
	copy(image[0x148:], []byte{0xb7, 0x10, 0xc8, 0x29, 0x30, 0x85, 0x18, 0xd4, 0x18, 0x60})
	write("image.sfc", image)
	write("bank00.cfg", []byte("bank = 00\nfunc Start 8101 entry_mx:1,0\nfunc More 8111 entry_mx:1,0\nfunc Next 8121 entry_mx:1,0\nfunc Last 8131 entry_mx:1,0\n"))
	write("compact-code.json", []byte(`"shipping"`))
	var name string
	for _, packed := range []bool{false, true} {
		if packed {
			write("compact-hot-pcs.txt", []byte("008000\n"))
		}
		o := Options{ConfigDir: dir, ROMPath: filepath.Join(dir, "image.sfc"), OutputDir: t.TempDir(), CompactCode: true, AllowStubs: true, ExperimentalPackedFlow: packed, ExperimentalSemanticIR: "algorithm-dispatch,algorithm-fill", LoopRegionReport: filepath.Join(dir, "command.json")}
		if _, err := Run(o); err != nil {
			t.Fatal(err)
		}
		read := func(path string) []byte {
			b, e := os.ReadFile(path)
			if e != nil {
				t.Fatal(e)
			}
			return b
		}
		var g regions.Graph
		if e := json.Unmarshal(read(o.LoopRegionReport), &g); e != nil {
			t.Fatal(e)
		}
		emitted := ""
		for _, plan := range g.State {
			if plan.Dispatch == nil || plan.Root.M != 1 || plan.Root.X != 0 {
				continue
			}
			if plan.Root.Address != 0x8101 || plan.End.Address != 0x8140 || !plan.Dispatch.MirrorPB {
				t.Fatalf("wrong continuation or bank proof %+v", plan)
			}
			emitted = plan.Helper
		}
		if emitted == "" {
			for i, n := range g.Nodes {
				if n.Start.M == 1 && n.Start.X == 0 {
					t.Logf("%d %x %v %v %s %s", i, n.Start.Address, n.Next, n.External, n.Return, n.Boundary)
				}
			}
			t.Fatal("lost dispatch helper")
		}
		if name != "" && name != emitted {
			t.Fatal("packing changed command helper")
		}
		name = emitted
		if !bytes.Contains(read(filepath.Join(o.OutputDir, "compact_v2.c")), []byte("int "+name+"(CpuState *cpu, uint16 entry_s, unsigned entry) {")) {
			t.Fatal("pruned helper definition")
		}
		if !bytes.Contains(read(filepath.Join(o.OutputDir, "bank00_v2.c")), []byte("if (_hrv && "+name+"(cpu, _entry_s, ")) {
			t.Fatal("missing entry guard")
		}
	}
}
