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

func packedRTLFixture() rom.Image {
	image := make(rom.Image, 0x10000)
	copy(image, []byte{
		0xc2, 0x30, 0xae, 0x41, 0x17, // REP #$30 / LDX $1741
		0xbf, 0, 0x83, 0, 0x85, 0x12, 0xbf, 1, 0x83, 0, 0x85, 0x14,
		0x05, 0x12, 0xf0, 0x1e, // ORA $12 / BEQ null
		0xda, 0xe2, 0x20, 0xa9, 0, 0x48, 0xc2, 0x20, 0xa9, 0x2a, 0x80, 0x48,
		0xe2, 0x20, 0xa5, 0x12, 0x48, 0xa6, 0x14, 0xca, 0xda, 0x6b,
		0xc2, 0x20, 0xfa, 0xe8, 0xe8, 0xe8, 0x80, 0xd2, 0x6b,
	})
	copy(image[0x300:], []byte{
		0, 0, 0, 0, 0, 0x84, 0, 0, 0, 1, 0x20, 0x84, 1, 0x20, 0x84,
		0, 0, 1, // unmapped record terminates the open prefix
		0, 0x40, 0x84,
	})
	image[0x400], image[0x8420], image[0x440] = 0x6b, 0x6b, 0x6b
	return image
}

func TestPackedRTLTargets(t *testing.T) {
	decode := func(t *testing.T, image rom.Image, o decoder.Options) []decoder.Variant {
		t.Helper()
		g, err := decoder.DecodeFunction(image, 0, 0x8000, 1, 1, decoder.Options{})
		if err != nil {
			t.Fatal(err)
		}
		before := len(g.Instructions)
		roots := decoder.PackedRTLTargets(image, g, o)
		rtl := g.Instructions[decoder.DecodeKey{PC: 0x802a, M: 1}]
		if len(g.Instructions) != before || (rtl != nil && rtl.Instruction.NativeReturnTable != nil) {
			t.Fatal("unexpected dispatch rewrite")
		}
		return roots
	}
	want := []decoder.Variant{
		{Address: 0x8400, M: 1}, {Address: 0x018420, M: 1},
		{Address: 0x802b}, {Address: 0x802b, X: 1}, {Address: 0x802b, M: 1}, {Address: 0x802b, M: 1, X: 1},
	}
	if got := decode(t, packedRTLFixture(), decoder.Options{}); !slices.Equal(got, want) {
		t.Fatalf("live handler and return variants: %+v", got)
	}
	for name, mutate := range map[string]func(rom.Image){
		"adjacent fields":   func(b rom.Image) { b[12]++ },
		"overlapping temps": func(b rom.Image) { b[16], b[39] = 0x13, 0x13 },
		"null check":        func(b rom.Image) { b[18]++ },
		"bank return":       func(b rom.Image) { b[25]++ },
		"address return":    func(b rom.Image) { b[30]++ },
		"handler bank":      func(b rom.Image) { b[36]++ },
		"handler address":   func(b rom.Image) { b[39]++ },
		"no decrement":      func(b rom.Image) { b[40] = 0xea },
		"bad stride":        func(b rom.Image) { b[47] = 0xea },
		"bad loop target":   func(b rom.Image) { b[50]++ },
		"wrong load widths": func(b rom.Image) { b[1] = 0x20 },
	} {
		t.Run(name, func(t *testing.T) {
			image := packedRTLFixture()
			mutate(image)
			if got := decode(t, image, decoder.Options{}); len(got) != 0 {
				t.Fatalf("spurious roots %+v", got)
			}
		})
	}
	for _, pc := range []uint32{0x8006, 0x802a, 0x802d} {
		if got := decode(t, packedRTLFixture(), decoder.Options{NativeReturnBarriers: [][2]uint32{{pc, pc}}}); len(got) != 0 {
			t.Fatalf("crossed barrier at %06x", pc)
		}
	}
	if got := decode(t, packedRTLFixture(), decoder.Options{NativeReturnBarriers: [][2]uint32{{0x8400, 0x8400}}}); !slices.Equal(got, want[1:]) {
		t.Fatalf("hook barrier %+v", got)
	}
	if got := decode(t, packedRTLFixture(), decoder.Options{DataRegions: []decoder.DataRegion{{Bank: 0, Start: 0x8400, End: 0x8404}}}); !slices.Equal(got, want[2:]) {
		t.Fatalf("data target %+v", got)
	}
	for _, o := range []decoder.Options{
		{DataRegions: []decoder.DataRegion{{Bank: 0, Start: 0x8300, End: 0x830b}}},
		{NativeReturnBarriers: [][2]uint32{{0x830b, 0x830b}}},
		{SiblingEntryPCs: map[uint16]struct{}{0x830b: {}}},
	} {
		if got := decode(t, packedRTLFixture(), o); !slices.Equal(got, slices.Concat(want[:1], want[2:])) {
			t.Fatalf("crossed table boundary %+v", got)
		}
	}
	image := packedRTLFixture()
	image[6], image[7], image[12], image[13] = 0xfe, 0xff, 0xff, 0xff
	copy(image[0x7ffe:], []byte{0, 0, 0x84})
	if got := decode(t, image, decoder.Options{}); !slices.Equal(got, want[2:]) {
		t.Fatalf("followed wrap %+v", got)
	}
}

func TestPackedRTLRegeneration(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	image := put("input.sfc", packedRTLFixture())
	put("bank01.cfg", []byte("bank = 01\n"))
	for _, mode := range []string{"off", "normal", "compact", "manual"} {
		cfg := "bank = 00\nfunc Root 8000 entry_mx:1,1\n"
		if mode != "off" {
			cfg += "auto_rtl_tables\n"
		}
		if mode == "manual" {
			cfg += "func Manual 8400 entry_mx:1,1\n"
		}
		put("bank00.cfg", []byte(cfg))
		out := filepath.Join(dir, mode)
		if _, err := Run(Options{ROMPath: image, ConfigDir: dir, OutputDir: out, Jobs: 2, CompactCode: mode == "compact"}); err != nil {
			t.Fatal(err)
		}
		has := func(file, name string) bool {
			b, err := os.ReadFile(filepath.Join(out, file+"_v2.c"))
			if err != nil {
				t.Fatal(err)
			}
			return strings.Contains(string(b), name)
		}
		if has("bank01", "bank_01_8420_M1X0") != (mode != "off") ||
			has("bank01", "bank_01_8420_M1X1") || has("bank00", "bank_00_8440") ||
			has("bank00", "bank_00_8400_M1X0") != (mode == "normal" || mode == "compact") ||
			has("bank00", "Manual_M1X0") || has("bank00", "Manual_M1X1") != (mode == "manual") {
			t.Fatalf("unexpected variants for %s", mode)
		}
	}
}
