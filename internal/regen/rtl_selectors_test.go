package regen

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func selectorFixture() rom.Image {
	b := make(rom.Image, 0x10000)
	copy(b, []byte{0xa9, 2, 0x22, 0, 0x81, 1, 0x6b})
	// A guard may reject the request. On the dispatch path PLA restores
	// the byte selector before saving X and forming an 8-bit index.
	copy(b[0x8100:], []byte{
		0x48, 0xad, 0x70, 0x12, 0x29, 4, 0xd0, 0x22, 0x68,
		0x86, 0x16, 0xe2, 0x30, 0x8d, 0x54, 0x10, 0x0a, 0x18, 0x6d, 0x54, 0x10, 0xaa,
		0xbf, 2, 0x83, 0, 0x48, 0xc2, 0x20, 0xbf, 0, 0x83, 0, 0x3a, 0x48,
		0xe2, 0x20, 0xc2, 0x10, 0xa6, 0x16, 0x6b, 0x68, 0x6b,
	})
	// A mapped neighbor and a different valid target after index wrapping.
	copy(b[0x303:], []byte{0, 0x87, 0, 0, 0x84, 0})
	copy(b[0x320:], []byte{0, 0x85, 0})
	b[0x400], b[0x500], b[0x700] = 0x6b, 0x6b, 0x6b
	return b
}

func TestRTLSelectorTargets(t *testing.T) {
	discover := func(t *testing.T, b rom.Image, o decoder.Options) []decoder.Variant {
		t.Helper()
		var facts []decoder.RTLSelectorFact
		for _, v := range []decoder.Variant{{Address: 0x18100, M: 1}, {Address: 0x8000, M: 1}} {
			g, err := decoder.DecodeFunction(b, byte(v.Address>>16), uint16(v.Address), v.M, v.X, decoder.Options{})
			if err != nil {
				t.Fatal(err)
			}
			facts = append(facts, decoder.RTLSelectorFacts(g, o, v.Address == 0x18100)...)
		}
		return decoder.RTLSelectorTargets(b, facts, o)
	}
	for _, test := range []struct {
		sel     byte
		address uint32
	}{{2, 0x8400}, {0x60, 0x8500}} {
		b := selectorFixture()
		b[1] = test.sel
		if got := discover(t, b, decoder.Options{}); !slices.Equal(got, []decoder.Variant{{Address: test.address, M: 1}}) {
			t.Fatalf("selector %x: %+v", test.sel, got)
		}
	}
	for name, mutate := range map[string]func(rom.Image){
		"dynamic input":      func(b rom.Image) { b[0] = 0xa5 },
		"other callee":       func(b rom.Image) { b[3] = 9 },
		"guard memory write": func(b rom.Image) { b[0x8101] = 0x8d },
		"no restore":         func(b rom.Image) { b[0x8108] = 0xea },
		"wrong carry":        func(b rom.Image) { b[0x8111] = 0x38 },
		"wrong temp":         func(b rom.Image) { b[0x8113]++ },
		"other bank":         func(b rom.Image) { b[0x8119]++ },
		"wrong offset":       func(b rom.Image) { b[0x8117]++ },
		"wrong adjustment":   func(b rom.Image) { b[0x8121] = 0x1a },
		"other X slot":       func(b rom.Image) { b[0x8128]++ },
		"unmapped":           func(b rom.Image) { b[0x307] = 0 },
		"wrap table": func(b rom.Image) {
			b[0x8117], b[0x8118], b[0x811e], b[0x811f] = 0xfa, 0xff, 0xf8, 0xff
			copy(b[0x7ffe:], []byte{0, 0x84, 0})
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := selectorFixture()
			mutate(b)
			if got := discover(t, b, decoder.Options{}); len(got) != 0 {
				t.Fatalf("unexpected roots %+v", got)
			}
		})
	}
	for _, pc := range []uint32{0x8001, 0x18105, 0x18121, 0x8400} {
		if got := discover(t, selectorFixture(), decoder.Options{NativeReturnBarriers: [][2]uint32{{pc, pc}}}); len(got) != 0 {
			t.Fatalf("crossed barrier %06x", pc)
		}
	}
}

func TestRTLSelectorRegeneration(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, b []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	path := put("test.sfc", selectorFixture())
	put("bank00.cfg", []byte("bank = 00\nfunc Caller 8000 entry_mx:1,0\n"))
	for _, mode := range []string{"off", "normal", "compact"} {
		cfg := "bank = 01\n"
		if mode != "off" {
			cfg += "auto_rtl_tables\n"
		}
		put("bank01.cfg", []byte(cfg))
		out := filepath.Join(dir, mode)
		if _, err := Run(Options{ROMPath: path, ConfigDir: dir, OutputDir: out, Jobs: 2, ExperimentalExactDirectCallMX: true, CompactCode: mode == "compact"}); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(out, "bank00_v2.c"))
		if err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]bool{"bank_00_8400_M1X0": mode != "off", "bank_00_8400_M1X1": false, "bank_00_8700": false, "bank_00_8500": false} {
			if strings.Contains(string(b), name) != want {
				t.Errorf("%s: %s want presence %t", mode, name, want)
			}
		}
	}
}
