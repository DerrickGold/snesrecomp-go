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

func rtlFieldFixture() rom.Image {
	b := make(rom.Image, 0x10000)
	// A staged word+bank, then a writer to a different slot.
	copy(b, []byte{0xa2, 0, 0x84, 0x8e, 0x70, 0x11, 0xa9, 1, 0x8d, 0x72, 0x11, 0xa2, 0, 0x87, 0x8e, 0x80, 0x11, 0xa9, 1, 0x8d, 0x82, 0x11, 0x6b})
	// A pair of overlapping word copies to $22,X and $23,X.
	copy(b[0x100:], []byte{0xad, 0x70, 0x11, 0x95, 0x22, 0xad, 0x71, 0x11, 0x95, 0x23, 0x6b})
	// The other bank dispatches through $22,X after a null test.
	copy(b[0x8100:], []byte{
		0xb5, 0x24, 0x8d, 0x32, 0x14, 0xc2, 0x20, 0xb5, 0x22, 0xf0, 0x21, 0x8d, 0x30, 0x14,
		0xe2, 0x20, 0xa9, 1, 0x48, 0xc2, 0x20, 0xa9, 0x2b, 0x81, 0x48,
		0xe2, 0x20, 0xad, 0x32, 0x14, 0x48, 0xc2, 0x20, 0x9c, 0x42, 0x15, 0xad, 0x30, 0x14,
		0x3a, 0x48, 0xe2, 0x20, 0x6b, 0x6b,
	})
	// Only a subsequent decode round can discover this direct update.
	copy(b[0x8400:], []byte{0xc2, 0x20, 0xa9, 0, 0x85, 0x95, 0x22, 0xe2, 0x20, 0xa9, 0, 0x95, 0x24, 0x6b})
	b[0x500], b[0x8700] = 0x6b, 0x6b
	return b
}

func TestRTLFieldTargets(t *testing.T) {
	discover := func(t *testing.T, b rom.Image, x uint8, o decoder.Options) []decoder.Variant {
		t.Helper()
		var facts []decoder.RTLFieldFact
		for _, v := range []decoder.Variant{{Address: 0x18100, M: 1, X: x}, {Address: 0x08000, M: 1}, {Address: 0x08100}, {Address: 0x18400, M: 1}} {
			g, err := decoder.DecodeFunction(b, byte(v.Address>>16), uint16(v.Address), v.M, v.X, decoder.Options{})
			if err != nil {
				t.Fatal(err)
			}
			facts = append(facts, decoder.RTLFieldFacts(g, o, v.Address == 0x18100)...)
		}
		return decoder.RTLFieldTargets(facts)
	}
	want := []decoder.Variant{{Address: 0x8500, M: 1}, {Address: 0x18400, M: 1},
		{Address: 0x1812c}, {Address: 0x1812c, X: 1}, {Address: 0x1812c, M: 1}, {Address: 0x1812c, M: 1, X: 1}}
	if got := discover(t, rtlFieldFixture(), 0, decoder.Options{}); !slices.Equal(got, want) {
		t.Fatalf("roots %+v", got)
	}
	if got := discover(t, rtlFieldFixture(), 1, decoder.Options{}); len(got) != 0 {
		t.Fatalf("index mismatch %+v", got)
	}
	for _, addr := range []uint32{0x8001, 0x8106, 0x18111} {
		if got := discover(t, rtlFieldFixture(), 0, decoder.Options{NativeReturnBarriers: [][2]uint32{{addr, addr}}}); len(got) != 0 {
			t.Fatalf("crossed barrier at %06x", addr)
		}
	}
	for name, mutate := range map[string]func(rom.Image){
		"wrong staging bank slot": func(b rom.Image) { b[9]++ },
		"wrong source offset":     func(b rom.Image) { b[0x106]++ },
		"wrong object field":      func(b rom.Image) { b[0x109]++ },
		"wrong bank field":        func(b rom.Image) { b[0x8101]++ },
		"wrong load mode":         func(b rom.Image) { b[0x8107] = 0xa5 },
		"wrong return bank":       func(b rom.Image) { b[0x8111]++ },
		"wrong return word":       func(b rom.Image) { b[0x8116]++ },
		"clobbered scratch":       func(b rom.Image) { b[0x8122], b[0x8123] = 0x30, 0x14 },
		"wrong scratch":           func(b rom.Image) { b[0x8125]++ },
		"missing decrement":       func(b rom.Image) { b[0x8127] = 0xea },
	} {
		t.Run(name, func(t *testing.T) {
			b := rtlFieldFixture()
			mutate(b)
			if got := discover(t, b, 0, decoder.Options{}); len(got) != 0 {
				t.Fatalf("unexpected roots %+v", got)
			}
		})
	}
}

func TestRTLFieldAbsoluteStores(t *testing.T) {
	b := rtlFieldFixture()
	copy(b[0x8400:], []byte{
		0xc2, 0x20, 0xa9, 0, 0x85, 0x99, 0x22, 0, 0xe2, 0x20, 0xa9, 0, 0x99, 0x24, 0,
		0xc2, 0x20, 0xa9, 0, 0x86, 0x9d, 0x22, 0, 0xe2, 0x20, 0xa9, 1, 0x9d, 0x24, 0,
		// Mixed X/Y writes, a high byte mismatch and an unrelated field.
		0xc2, 0x20, 0xa9, 0, 0x87, 0x99, 0x22, 0, 0xe2, 0x20, 0xa9, 1, 0x9d, 0x24, 0,
		0xc2, 0x20, 0xa9, 0, 0x88, 0x99, 0x22, 1, 0xe2, 0x20, 0xa9, 1, 0x99, 0x24, 1,
		0xc2, 0x20, 0xa9, 0, 0x89, 0x99, 0x23, 0, 0xe2, 0x20, 0xa9, 1, 0x99, 0x25, 0, 0x6b,
	})
	var facts []decoder.RTLFieldFact
	for _, v := range []decoder.Variant{{Address: 0x18100, M: 1}, {Address: 0x08000, M: 1}, {Address: 0x08100}, {Address: 0x18400, M: 1}} {
		g, err := decoder.DecodeFunction(b, byte(v.Address>>16), uint16(v.Address), v.M, v.X, decoder.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if v.Address == 0x18400 && len(decoder.RTLFieldFacts(g, decoder.Options{}, false)) != 0 {
			t.Fatal("inferred an absolute field from an unrelated producer bank")
		}
		facts = append(facts, decoder.RTLFieldFacts(g, decoder.Options{}, v.Address>>16 == 1)...)
	}
	got := decoder.RTLFieldTargets(facts)
	want := []decoder.Variant{{Address: 0x8500, M: 1}, {Address: 0x18400, M: 1}, {Address: 0x18600, M: 1},
		{Address: 0x1812c}, {Address: 0x1812c, X: 1}, {Address: 0x1812c, M: 1}, {Address: 0x1812c, M: 1, X: 1}}
	if !slices.Equal(got, want) {
		t.Fatalf("absolute store roots %+v", got)
	}
}

func rtlLongFieldFixture() rom.Image {
	b := rtlFieldFixture()
	// An alternate dispatch arm sets the same bank scratch and branches to
	// the address store at $01:810B. Its zero case uses the original reader.
	copy(b[0x80ef:], []byte{
		0xbf, 3, 0x29, 0x7e, 0x8d, 0x32, 0x14, 0xc2, 0x20, 0xbf, 1, 0x29, 0x7e, 0xd0, 0x0d, 0xe2, 0x20,
	})
	// Discover the paired stores after the staged and direct updates.
	// A second pair has identical low offsets in a different bank.
	copy(b[0x500:], []byte{
		0xc2, 0x20, 0xa9, 0, 0x88, 0x9f, 1, 0x29, 0x7e, 0xe2, 0x20, 0xa9, 1, 0x9f, 3, 0x29, 0x7e,
		0xc2, 0x20, 0xa9, 0, 0x89, 0x9f, 1, 0x29, 0x7f, 0xe2, 0x20, 0xa9, 1, 0x9f, 3, 0x29, 0x7f, 0x6b,
	})
	b[0x8800], b[0x8900] = 0x6b, 0x6b
	return b
}

func TestRTLFieldLongJoin(t *testing.T) {
	discover := func(t *testing.T, b rom.Image, o decoder.Options) []decoder.Variant {
		t.Helper()
		var facts []decoder.RTLFieldFact
		for _, v := range []decoder.Variant{{Address: 0x180ef, M: 1}, {Address: 0x08000, M: 1}, {Address: 0x08100}, {Address: 0x08500, M: 1}} {
			g, err := decoder.DecodeFunction(b, byte(v.Address>>16), uint16(v.Address), v.M, v.X, decoder.Options{})
			if err != nil {
				t.Fatal(err)
			}
			facts = append(facts, decoder.RTLFieldFacts(g, o, v.Address == 0x180ef)...)
		}
		return decoder.RTLFieldTargets(facts)
	}
	base := []decoder.Variant{{Address: 0x18400, M: 1}, {Address: 0x1812c}, {Address: 0x1812c, X: 1}, {Address: 0x1812c, M: 1}, {Address: 0x1812c, M: 1, X: 1}}
	want := slices.Insert(slices.Clone(base), 1, decoder.Variant{Address: 0x18800, M: 1})
	if got := discover(t, rtlLongFieldFixture(), decoder.Options{}); !slices.Equal(got, want) {
		t.Fatalf("wrong long roots %+v", got)
	}
	for _, pc := range []uint32{0x180fa, 0x8506} {
		if got := discover(t, rtlLongFieldFixture(), decoder.Options{NativeReturnBarriers: [][2]uint32{{pc, pc}}}); !slices.Equal(got, base) {
			t.Fatalf("crossed barrier %06x: %+v", pc, got)
		}
	}
	for name, mutate := range map[string]func(rom.Image){
		"wrong scratch":          func(b rom.Image) { b[0x80f4]++ },
		"mixed read banks":       func(b rom.Image) { b[0x80f2]++ },
		"mixed write banks":      func(b rom.Image) { b[0x508]++ },
		"wrong bank byte offset": func(b rom.Image) { b[0x50e]++ },
		"missing branch":         func(b rom.Image) { b[0x80fc] = 0xf0 },
		"bypass store":           func(b rom.Image) { b[0x80fd] = 0x10 },
		"null address":           func(b rom.Image) { b[0x504] = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			b := rtlLongFieldFixture()
			mutate(b)
			if got := discover(t, b, decoder.Options{}); !slices.Equal(got, base) {
				t.Errorf("unexpected roots %+v", got)
			}
		})
	}
}

func TestRTLFieldPairedInitializers(t *testing.T) {
	fixture := func() rom.Image {
		b := rtlLongFieldFixture()
		// A second long reader for the next triple in the same record.
		// Its taken edge joins the same synthetic RTL as the earlier reader.
		copy(b[0x80de:], []byte{
			0xbf, 6, 0x29, 0x7e, 0x8d, 0x32, 0x14, 0xc2, 0x20, 0xbf, 4, 0x29, 0x7e, 0xd0, 0x1e, 0xe2, 0x20,
		})
		// A dp,X update, both bank bytes, then both address words.
		// The two targets have different banks and the higher field is first.
		copy(b[0x8400:], []byte{
			0xc2, 0x20, 0xa9, 0, 0x85, 0x95, 0x22, 0xe2, 0x20, 0xa9, 0, 0x95, 0x24,
			0xa9, 1, 0x9d, 6, 0x29, 0xa9, 0, 0x9d, 3, 0x29, 0xc2, 0x20,
			0xa9, 0, 0x87, 0x9d, 4, 0x29, 0xa9, 0, 0x88, 0x9d, 1, 0x29, 0xe2, 0x20, 0x6b,
		})
		return b
	}
	discover := func(b rom.Image, producer bool, barriers ...[2]uint32) []decoder.Variant {
		t.Helper()
		var facts []decoder.RTLFieldFact
		for _, v := range []decoder.Variant{{Address: 0x180de, M: 1}, {Address: 0x08000, M: 1}, {Address: 0x08100}, {Address: 0x18400, M: 1}} {
			g, err := decoder.DecodeFunction(b, byte(v.Address>>16), uint16(v.Address), v.M, v.X, decoder.Options{})
			if err != nil {
				t.Fatal(err)
			}
			o := decoder.Options{NativeReturnBarriers: barriers}
			facts = append(facts, decoder.RTLFieldFacts(g, o, v.Address == 0x180de || producer && v.Address == 0x18400)...)
		}
		return decoder.RTLFieldTargets(facts)
	}
	base := []decoder.Variant{{Address: 0x8500, M: 1}, {Address: 0x18400, M: 1},
		{Address: 0x1812c}, {Address: 0x1812c, X: 1}, {Address: 0x1812c, M: 1}, {Address: 0x1812c, M: 1, X: 1}}
	want := slices.Insert(slices.Clone(base), 1, decoder.Variant{Address: 0x8800, M: 1})
	want = slices.Insert(want, 3, decoder.Variant{Address: 0x18700, M: 1})
	if got := discover(fixture(), true); !slices.Equal(got, want) {
		t.Fatalf("paired callback roots %+v", got)
	}
	if got := discover(fixture(), false); !slices.Equal(got, base) {
		t.Fatalf("unapproved producer bank %+v", got)
	}
	for _, addr := range []uint32{0x180df, 0x180f1, 0x18410, 0x1841e, 0x18426} {
		if got := discover(fixture(), true, [2]uint32{addr, addr}); !slices.Equal(got, base) {
			t.Fatalf("crossed barrier %06x: %+v", addr, got)
		}
	}
	for name, mutate := range map[string]func(rom.Image){
		"different reader banks":  func(b rom.Image) { b[0x80e1], b[0x80ea] = 0x7f, 0x7f },
		"different guest scratch": func(b rom.Image) { b[0x80e3]++ },
		"mixed index":             func(b rom.Image) { b[0x840f] = 0x99 },
		"wrong bank offset":       func(b rom.Image) { b[0x8410]++ },
		"wrong word offset":       func(b rom.Image) { b[0x8423]++ },
		"nonadjacent triples":     func(b rom.Image) { b[0x8410]++; b[0x841d]++ },
		"wrong width reset":       func(b rom.Image) { b[0x8426] = 0x21 },
	} {
		t.Run(name, func(t *testing.T) {
			b := fixture()
			mutate(b)
			if got := discover(b, true); !slices.Equal(got, base) {
				t.Fatalf("admitted unrelated callbacks %+v", got)
			}
		})
	}
}

func TestRTLFieldRegeneration(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, b []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	path := put("test.sfc", rtlLongFieldFixture())
	put("bank00.cfg", []byte("bank = 00\nfunc Write 8000 entry_mx:1,0\nfunc CopyField 8100 entry_mx:0,0\n"))
	for _, mode := range []string{"off", "normal", "compact", "manual", "data"} {
		cfg := "bank = 01\nfunc Dispatch 80EF entry_mx:1,0\n"
		if mode != "off" {
			cfg += "auto_rtl_fields\n"
		}
		if mode == "manual" {
			cfg += "func Custom 8400 entry_mx:1,1\n"
		}
		if mode == "data" {
			cfg += "data_region 01 8400 840f\n"
		}
		put("bank01.cfg", []byte(cfg))
		out := filepath.Join(dir, mode)
		if _, err := Run(Options{ROMPath: path, ConfigDir: dir, OutputDir: out, Jobs: 2, CompactCode: mode == "compact"}); err != nil {
			t.Fatal(err)
		}
		for file, checks := range map[string]map[string]bool{
			"bank00": {"bank_00_8500_M1X0": mode == "normal" || mode == "compact"},
			"bank01": {"bank_01_8400_M1X0": mode == "normal" || mode == "compact", "Custom_M1X1": mode == "manual",
				"bank_01_8800_M1X0": mode == "normal" || mode == "compact", "bank_01_8900": false,
				"Custom_M1X0": false, "bank_01_8700": false, "bank_01_8400_M1X1": false},
		} {
			b, err := os.ReadFile(filepath.Join(out, file+"_v2.c"))
			if err != nil {
				t.Fatal(err)
			}
			for sym, want := range checks {
				if strings.Contains(string(b), sym) != want {
					t.Errorf("%s/%s: want %s presence %t", mode, file, sym, want)
				}
			}
		}
	}
}
