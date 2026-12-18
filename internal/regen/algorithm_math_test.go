package regen

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
	"github.com/DerrickGold/snesrecomp-go/internal/mathir"
)

// The adapter runs after decoding and before any choice between native
// and packed lowering can hide the guest operations. Reporting a match
// must not change the generated program.
func TestAlgorithmMathReport(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	rom := make([]byte, 0x8000)
	// CLD, ASL, CLC, ADC #3, RTS. Also try the same expression
	// with an unknown decimal mode, then with explicit SED.
	copy(rom[0x100:], []byte{0xd8, 0x0a, 0x18, 0x69, 3, 0, 0x60})
	copy(rom[0x200:], rom[0x101:0x107])
	copy(rom[0x300:], rom[0x100:0x107])
	rom[0x300] = 0xf8
	write("image.sfc", rom)
	write("bank00.cfg", []byte("bank = 00\nfunc Binary 8100 entry_mx:0,0\nfunc Guard 8200 entry_mx:0,0\nfunc Decimal 8300 entry_mx:0,0\n"))
	write("compact-code.json", []byte(`"shipping"`))
	var previous *regions.MathSummary
	for _, packed := range []bool{false, true} {
		if packed {
			write("compact-hot-pcs.txt", []byte("008000\n"))
		}
		var control map[string]string
		for _, flag := range []string{"", "algorithm-ir"} {
			o := Options{ConfigDir: dir, ROMPath: filepath.Join(dir, "image.sfc"), OutputDir: t.TempDir(), CompactCode: true, AllowStubs: true, ExperimentalPackedFlow: packed, ExperimentalSemanticIR: flag, LoopRegionReport: filepath.Join(dir, "loops.json")}
			if _, err := Run(o); err != nil {
				t.Fatal(err)
			}
			paths, err := filepath.Glob(filepath.Join(o.OutputDir, "*.c"))
			if err != nil || len(paths) == 0 {
				t.Fatalf("no sources %v", err)
			}
			source := map[string]string{}
			for _, p := range paths {
				source[filepath.Base(p)] = string(read(p))
			}
			var g regions.Graph
			if err := json.Unmarshal(read(o.LoopRegionReport), &g); err != nil {
				t.Fatal(err)
			}
			if flag == "" {
				control = source
				if g.Algorithms != nil {
					t.Fatal("unexpected lift")
				}
				continue
			}
			if !maps.Equal(control, source) {
				t.Fatal("report changed C")
			}
			if g.Algorithms == nil || g.Algorithms.Math == nil {
				t.Fatal("missing math summary")
			}
			s := g.Algorithms.Math
			if s.Patterns[mathir.Affine] != 1 || s.NeedsBinary[mathir.Affine] != 1 || s.Patterns[mathir.Scale] != 3 {
				t.Fatalf("wrong math summary %+v", s)
			}
			if packed && !reflect.DeepEqual(s, previous) {
				t.Fatal("different packed and native analysis")
			}
			previous = s
		}
	}
}
