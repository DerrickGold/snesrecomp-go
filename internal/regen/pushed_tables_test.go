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

func pushedFixture() *repository {
	b := make(rom.Image, 0x10000)
	copy(b, []byte{
		0xbf, 0x25, 0x87, 0, 0x9d, 0x67, 0x12, // Copy an indexed ROM byte to a field.
		0xc2, 0x20, 0xa9, 0x40, 0x88, 0x85, 0x32, // $32 = $8840
		0xe2, 0x20, 0xa9, 0, 0x85, 0x34, // $34 = bank 0
		0x5c, 0, 0x81, 1, // jump to another bank
	})
	copy(b[0x8100:], []byte{
		0xbd, 0x67, 0x12, 0xc2, 0x20, 0x29, 7, 0, // 3-bit selector
		0x0a, 0x0a, 0x0a, 0xa8, // Y = A * 8
		0xe2, 0x20, 0xb7, 0x32, 0x48, 0xc8, // push bank and advance one byte
		0xc2, 0x20, 0xb7, 0x32, 0x48, // push word
		0xe2, 0x30, 0x6b, // RTL, both short
	})
	copy(b[0x840:], []byte{
		1, 0x98, 0x89, 3, 4, 5, 6, 7,
		0, 0xaa, 0x8c, 8, 9, 8, 7, 6,
		1, 0x98, 0x89, 1, 1, 2, 3, 5, // legal repeated entry
		0x7e, 0x10, 0x82, 0, 0, 0, 0, 0, // invalid bank terminates the prefix
		1, 0xbb, 0x85, 0, 0, 0, 0, 0,
	})
	return &repository{image: b, byBank: map[byte]*bankState{0: {ID: 0}, 1: {ID: 1}}}
}

func pushedDecode(t *testing.T, r *repository, bank byte, at uint16, m, x uint8) *decoder.Graph {
	t.Helper()
	g, err := decoder.DecodeFunction(r.image, bank, at, m, x, decoder.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestPushedTable(t *testing.T) {
	r := pushedFixture()
	g := pushedDecode(t, r, 0, 0x8000, 1, 0)
	h := pushedDecode(t, r, 1, 0x8100, 1, 0)
	if got := discoverPushedTables(r, []*decoder.Graph{g, pushedDecode(t, r, 1, 0x8100, 1, 1)}); len(got) != 0 {
		t.Fatalf("matched a dispatcher at a different width: %+v", got)
	}
	got := discoverPushedTables(r, []*decoder.Graph{h, g, g})
	want := []decoder.Variant{{Address: 0x18999, M: 1, X: 1}, {Address: 0x08cab, M: 1, X: 1}, {Address: 0x18999, M: 1, X: 1}}
	if len(got) != 1 || got[0].Base != 0x8840 || got[0].Entry != 0x8000 || got[0].Site != 0x18119 ||
		got[0].Transfer != 0x8014 || got[0].Helper != 0x18100 || got[0].M != 1 || got[0].X != 0 ||
		!got[0].Stream || got[0].ReadPC != 0x8000 || got[0].Stride != 8 || got[0].Pointer != 0x32 || !slices.Equal(got[0].Targets, want) {
		t.Fatalf("wrong targets %+v", got)
	}
}

func TestPushedTableBounds(t *testing.T) {
	for name, test := range map[string]struct {
		mutate func(*repository)
		n      int
	}{
		"wrong pointer bank":     {func(r *repository) { r.image[19]++ }, 0},
		"mismatched pointer":     {func(r *repository) { r.image[0x8115]++ }, 0},
		"skipped increment":      {func(r *repository) { r.image[0x8111] = 0xea }, 0},
		"wrong return":           {func(r *repository) { r.image[0x8119] = 0x60 }, 0},
		"selector mask":          {func(r *repository) { r.image[0x8106] = 1 }, 2},
		"handler overlaps table": {func(r *repository) { r.image[0x849], r.image[0x84a] = 0x44, 0x88 }, 1},
		"data target":            {func(r *repository) { r.allDataRegions = []decoder.DataRegion{{Bank: 0, Start: 0x8cab, End: 0x8cad}} }, 1},
		"table bound":            {func(r *repository) { r.allDataRegions = []decoder.DataRegion{{Bank: 0, Start: 0x8840, End: 0x8850}} }, 2},
		"helper override":        {func(r *repository) { r.nativeReturnBarriers = [][2]uint32{{0x1810f, 0x1810f}} }, 0},
		"table override":         {func(r *repository) { r.nativeReturnBarriers = [][2]uint32{{0x8849, 0x884a}} }, 1},
	} {
		t.Run(name, func(t *testing.T) {
			r := pushedFixture()
			test.mutate(r)
			got := discoverPushedTables(r, []*decoder.Graph{pushedDecode(t, r, 0, 0x8000, 1, 0), pushedDecode(t, r, 1, 0x8100, 1, 0)})
			if len(got) == 0 && test.n != 0 || len(got) > 0 && len(got[0].Targets) != test.n {
				t.Fatalf("unexpected table: %+v", got)
			}
		})
	}
}

func TestPushedTableRTS(t *testing.T) {
	r := pushedFixture()
	copy(r.image[0x8200:], []byte{
		0xa9, 0x70, 0x8c, 0x85, 0x7c, 0xe2, 0x20, 0xa9, 0, 0x85, 0x7e,
		0xa5, 0x43, 0xc2, 0x20, 0x29, 3, 0, 0x0a, 0xa8, // stride two
		0xb7, 0x7c, 0x3a, 0x48, 0x60, // DEC compensates for RTS
	})
	copy(r.image[0xc70:], []byte{0x12, 0x93, 0x34, 0x95, 0, 0})
	got := discoverPushedTables(r, []*decoder.Graph{pushedDecode(t, r, 1, 0x8200, 0, 0)})
	if len(got) != 1 || got[0].Stream || got[0].Stride != 2 || got[0].Transfer != 0 || got[0].Helper != 0 ||
		!slices.Equal(got[0].Targets, []decoder.Variant{{Address: 0x19312}, {Address: 0x19534}}) {
		t.Fatalf("wrong RTS targets %+v", got)
	}
}

func TestPushedTableRegeneration(t *testing.T) {
	dir := t.TempDir()
	image := pushedFixture().image
	image[0x8999], image[0xcab], image[0x85bc] = 0x6b, 0x6b, 0x6b
	for name, contents := range map[string][]byte{
		"test.sfc":   image,
		"bank00.cfg": []byte("bank = 00\nfunc Select 8000 entry_mx:1,0\n"),
		"bank01.cfg": []byte("bank = 01\nfunc Dispatch 8100 entry_mx:1,0\n"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, mode := range []string{"disabled", "ordinary", "compact"} {
		t.Run(mode, func(t *testing.T) {
			on := mode != "disabled"
			opt := Options{ROMPath: filepath.Join(dir, "test.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, mode), Jobs: 2, ExperimentalPushedTables: on, CompactCode: mode == "compact"}
			if _, err := Run(opt); err != nil {
				t.Fatal(err)
			}
			out := outputOf(t, opt)
			for symbol, want := range map[string]bool{
				"bank_01_8999_M1X1": on, "bank_00_8CAB_M1X1": on, "bank_01_8999_M1X0": false, "bank_01_85BC": false,
				"JML to pushed dispatcher": on,
			} {
				if strings.Contains(out, symbol) != want {
					t.Errorf("expected %s present=%t", symbol, want)
				}
			}
		})
	}
}
