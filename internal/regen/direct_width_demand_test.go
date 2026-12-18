package regen

import (
	"math/bits"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestDirectWidthDemandGuards(t *testing.T) {
	// A bit at position (M << 1 | X) denotes a demanded width pair.
	const all = 0b1111
	tests := []struct {
		name   string
		prefix []byte
		need   uint8
	}{
		{"entry", nil, 0b0100},
		{"explicit", []byte{0xc2, 0x20, 0xe2, 0x10}, 0b0010},
		{"untracked status", []byte{0x28}, all},
		{"saved status displaced", []byte{0x08, 0x48, 0x28}, all},
		{"exchange", []byte{0xfb}, all},
		{"M restated", []byte{0x28, 0xe2, 0x20}, 0b1100},
		{"X restated", []byte{0x28, 0xc2, 0x10}, 0b0101},
		{"both restated", []byte{0x28, 0xe2, 0x30}, 0b1000},
		{"conditional status", []byte{0xd0, 1, 0x28}, all},
		{"loop status", []byte{0xd0, 3, 0x28, 0x80, 0xfb}, all},
		{"indirect child", []byte{0xfc, 0x20, 0x80}, all},
		{"partial entry into child", []byte{0x28, 0xe2, 0x20, 0x20, 0x30, 0x80}, all},
		{"terminating interrupt", []byte{0x40}, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			image := make(rom.Image, 0x8000)
			copy(image, tc.prefix)
			copy(image[len(tc.prefix):], []byte{0x20, 0, 0x81, 0x60})
			copy(image[0x20:], []byte{0x30, 0x80})
			image[0x30] = 0x60
			g, err := decoder.DecodeFunction(image, 0, 0x8000, 1, 0, decoder.Options{IndirectDispatch: map[uint32]decoder.DispatchAuth{
				0x8000: {Count: 1, IndexReg: "X", TableBases: []uint16{0x8020}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			check := func(forced map[uint32][2]uint8, want uint8) {
				t.Helper()
				var got uint8
				for v, evidence := range discoverGraphDemandEvidenceWithPolicy(g, nil, false, forced, true) {
					if v.Address == 0x8100 {
						got |= 1 << (v.M<<1 | v.X)
						if evidence.Static {
							t.Fatal("inferred widths are not proof evidence")
						}
					}
				}
				if got != want {
					t.Fatalf("widths = %04b, want %04b", got, want)
				}
			}
			check(nil, tc.need)
			if tc.need != 0 {
				check(map[uint32][2]uint8{0x8000 + uint32(len(tc.prefix)): {0, 1}}, 0b0010)
			}
		})
	}
}

func TestDirectWidthDemandPreservesLiveDispatch(t *testing.T) {
	dir := t.TempDir()
	image := make(rom.Image, 0x10000)
	// Direct JSR → JSL → JML → JMP (abs,X). A separate external root uses another
	// width at the final target and must remain in the public registry.
	copy(image, []byte{0xa5, 0x12, 0x69, 0x14, 0x85, 0x16, 0x20, 0, 0x81, 0x60})
	copy(image[0x100:], []byte{0x22, 0, 0x82, 1, 0x60})
	copy(image[0x8200:], []byte{0x5c, 0, 0x83, 0})
	copy(image[0x300:], []byte{0x7c, 0x10, 0x83})
	copy(image[0x310:], []byte{0, 0x84})
	image[0x400] = 0x6b
	for name, data := range map[string][]byte{
		"fixture.sfc": image,
		"bank00.cfg":  []byte("bank = 00\nfunc Entry 8000 entry_mx:1,0\nfunc Other 8300 entry_mx:0,1\nindirect_dispatch 8300 1 idx:X tables:8310 transfer:tail\n"),
		"bank01.cfg":  []byte("bank = 01\n"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, mode := range []string{"off", "normal", "compact", "packed"} {
		t.Run(mode, func(t *testing.T) {
			o := Options{ROMPath: filepath.Join(dir, "fixture.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, mode), Jobs: 2,
				ExperimentalDirectWidthDemand: mode != "off", CompactCode: mode == "compact" || mode == "packed"}
			if mode == "packed" {
				o.Optimization.Profile = "shipping"
				o.Optimization.Overrides = []string{"packed-runs"}
			}
			r, err := Run(o)
			if err != nil {
				t.Fatal(err)
			}
			want := 7
			if mode == "off" {
				want = 17
			}
			if r.FinalEntries != want || len(r.StaticEntryDiscoveries) != 0 {
				t.Fatalf("entries %d, want %d, discoveries %+v", r.FinalEntries, want, r.StaticEntryDiscoveries)
			}
			read := func(name string) string {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(o.OutputDir, name))
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			registry := read("dispatch_v2.c")
			for _, name := range []string{"bank_00_8100_M1X0", "bank_01_8200_M1X0", "Other_M1X0", "Other_M0X1", "bank_00_8400_M1X0", "bank_00_8400_M0X1"} {
				if !strings.Contains(registry, name) {
					t.Fatalf("missing %s:\n%s", name, registry)
				}
			}
			if strings.Contains(registry, "bank_00_8100_M0X0") != (mode == "off") ||
				strings.Contains(registry, "bank_00_8400_M1X1") != (mode == "off") {
				t.Fatalf("unexpected registry:\n%s", registry)
			}
			bank := read("bank00_v2.c")
			if strings.Contains(bank, "exact live M/X direct call") ||
				(mode == "normal" && !strings.Contains(bank, "sr_missing_mx_variant_warn")) {
				t.Fatal("missing live M/X fallback")
			}
			if o.CompactCode {
				// The equivalent tails may share an out-of-line helper.
				src := bank + read(codegen.CompactSource)
				if !strings.Contains(src, "sr_compact_call(") || !strings.Contains(src, "sr_compact_dispatch_indexed(cpu,") {
					t.Fatal("expected live compact routes for the call and the indexed tail")
				}
				if mode == "packed" && !strings.Contains(src, "sr_compact_run_block(") {
					t.Fatal("packed fixture did not exercise a packed run")
				}
			}
		})
	}
}

func TestDirectWidthDemandTableGuard(t *testing.T) {
	image := make(rom.Image, 0x8000)
	copy(image, []byte{0x7c, 0x20, 0x80})
	copy(image[0x20:], []byte{0, 0x81})
	image[0x100] = 0x60
	g, err := decoder.DecodeFunction(image, 0, 0x8000, 1, 0, decoder.Options{IndirectDispatch: map[uint32]decoder.DispatchAuth{
		0x8000: {Count: 1, IndexReg: "X", TableBases: []uint16{0x8020}, Transfer: "tail"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	d := g.Instructions[g.Entry]
	original := *d.Instruction
	if !widthPreservingTable(&original) {
		t.Fatal("closed indexed jump not recognized")
	}
	for _, name := range []string{"open", "return", "terminal", "forced status", "parallel", "other table", "other index", "other opcode"} {
		t.Run(name, func(t *testing.T) {
			i := original
			switch name {
			case "open":
				i.DispatchOpen = true
			case "return":
				i.DispatchReturn = new(uint16)
			case "terminal":
				i.DispatchTerminal = true
			case "forced status":
				i.DispatchSEP = 0x20
			case "parallel":
				i.DispatchTableBase = []uint16{0x8020, 0x8030}
			case "other table":
				i.DispatchTableBase = []uint16{0x8090}
			case "other index":
				i.DispatchIndexReg = "Y"
			case "other opcode":
				i.Opcode, i.Mnemonic = 0xfc, "JSR"
			}
			d.Instruction = &i
			got := discoverGraphDemandEvidenceWithPolicy(g, nil, false, nil, true)
			if len(got) != 4 {
				t.Fatalf("expected all four widths, got %+v", got)
			}
		})
	}
}

func TestDirectWidthDemandMixedChildExit(t *testing.T) {
	for _, tc := range []struct {
		name         string
		child        []byte
		otherEntries int
		want         uint8 // bit at (M << 1 | X)
	}{
		{"M varies", []byte{0xd0, 2, 0xc2, 0x20, 0x60}, 0, 0b0101},
		{"X varies", []byte{0xd0, 2, 0xe2, 0x10, 0x60}, 0, 0b1100},
		{"both vary together", []byte{0xd0, 4, 0xc2, 0x20, 0xe2, 0x10, 0x60}, 0, 0b1111},
		{"both vary independently", []byte{0xd0, 2, 0xc2, 0x20, 0x90, 2, 0xe2, 0x10, 0x60}, 0, 0b1111},
		{"no observed return", []byte{0x80, 0xfe}, 0, 0b0100},
		{"mixed grandchild but no child return", []byte{0x20, 0, 0x84, 0x80, 0xfe}, 1, 0b0100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			image := make(rom.Image, 0x8000)
			// The first call may change either or both bits of P. The
			// second temporarily changes both but restores its entry
			// status. The third must still accept every possible result.
			copy(image, []byte{0x20, 0, 0x81, 0x20, 0, 0x82, 0x20, 0, 0x83, 0x60})
			copy(image[0x100:], tc.child)
			copy(image[0x200:], []byte{0x08, 0xc2, 0x30, 0x28, 0x60})
			image[0x300] = 0x60
			copy(image[0x400:], []byte{0xd0, 2, 0xc2, 0x20, 0x60})
			o := Options{ROMPath: filepath.Join(dir, "fixture.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"), Jobs: 2, ExperimentalDirectWidthDemand: true}
			if err := os.WriteFile(o.ROMPath, image, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "bank00.cfg"), []byte("bank = 00\nfunc Entry 8000 entry_mx:1,0\n"), 0600); err != nil {
				t.Fatal(err)
			}
			r, err := Run(o)
			if err != nil {
				t.Fatal(err)
			}
			if want := 2 + tc.otherEntries + 2*bits.OnesCount8(tc.want); r.FinalEntries != want {
				t.Fatalf("entries %d, want %d", r.FinalEntries, want)
			}
			d, err := os.ReadFile(filepath.Join(o.OutputDir, "dispatch_v2.c"))
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{"bank_00_8200", "bank_00_8300"} {
				var got uint8
				for i, suffix := range []string{"_M0X0", "_M0X1", "_M1X0", "_M1X1"} {
					if strings.Contains(string(d), f+suffix) {
						got |= 1 << i
					}
				}
				if got != tc.want {
					t.Fatalf("%s widths = %04b, want %04b", f, got, tc.want)
				}
			}
		})
	}
}
