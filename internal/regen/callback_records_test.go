package regen

import (
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func callbackTestRoots(t *testing.T, repo *repository, entries ...decoder.Variant) []indirectRoot {
	t.Helper()
	var graphs []*decoder.Graph
	for _, e := range entries {
		g, err := decoder.DecodeFunction(repo.image, byte(e.Address>>16), uint16(e.Address), e.M, e.X, decoder.Options{})
		if err != nil {
			t.Fatal(err)
		}
		graphs = append(graphs, g)
	}
	got := discoverCallbackRecords(repo, graphs)
	slices.Reverse(graphs)
	if again := discoverCallbackRecords(repo, append(graphs, graphs...)); !slices.Equal(again, got) {
		t.Fatalf("order-dependent evidence: %v then %v", got, again)
	}
	return got
}

func TestCallbackRecordLiterals(t *testing.T) {
	b := rtlLongFieldFixture()
	copy(b[0x600:], []byte{
		0xa9, 1, 0x99, 3, 0x29, // set long reader's bank via abs,Y
		0xa9, 0, 0x99, 0x24, 0, // and the short reader's bank
		0xc2, 0x20,
		0xa9, 0, 0x88, 0x99, 1, 0x29,
		0xa9, 0, 0x89, 0x99, 0x22, 0, 0x6b,
	})
	reader, writer := decoder.Variant{Address: 0x180ef, M: 1}, decoder.Variant{Address: 0x8600, M: 1}
	r := &repository{image: b}
	want := []indirectRoot{
		{Target: decoder.Variant{Address: 0x18800, M: 1}, Site: 0x1812b, Source: 0x860f, Kind: "literal-field"},
		{Target: decoder.Variant{Address: 0x8900, M: 1}, Site: 0x1812b, Source: 0x8615, Kind: "literal-field"},
	}
	if got := callbackTestRoots(t, r, writer, reader); !slices.Equal(got, want) {
		t.Fatalf("interleaved stores: %+v", got)
	}
	if got := callbackTestRoots(t, r, writer); len(got) != 0 {
		t.Fatalf("writer without reader: %+v", got)
	}
	for n, mutate := range map[string]func(rom.Image){
		"mixed indices": func(b rom.Image) { b[0x60f] = 0x9d },
		"wrong byte":    func(b rom.Image) { b[0x603]++ },
		"wrong page":    func(b rom.Image) { b[0x604]++ },
		"other index":   func(b rom.Image) { b[0x602] = 0x9d },
		"missing DEC":   func(b rom.Image) { b[0x8127] = 0xea },
	} {
		t.Run(n, func(t *testing.T) {
			c := slices.Clone(b)
			mutate(c)
			for _, got := range callbackTestRoots(t, &repository{image: c}, reader, writer) {
				if got.Target.Address == 0x18800 {
					t.Fatalf("unexpected pairing: %+v", got)
				}
			}
		})
	}
	for _, addr := range []uint32{0x8603, 0x860f, 0x180fa, 0x18800} {
		r.nativeReturnBarriers = [][2]uint32{{addr, addr}}
		for _, got := range callbackTestRoots(t, r, reader, writer) {
			if got.Target.Address == 0x18800 {
				t.Fatalf("crossed barrier %x: %+v", addr, got)
			}
		}
	}
}

func TestCallbackRecordStaging(t *testing.T) {
	b := rtlFieldFixture()
	copy(b[0x600:], []byte{
		0xad, 0x80, 0x11, 0x99, 0x22, 0, // address word
		0xe2, 0x20, 0xad, 0x82, 0x11, 0x99, 0x24, 0, 0x6b, // bank
	})
	r := &repository{image: b}
	args := []decoder.Variant{{Address: 0x8000, M: 1}, {Address: 0x8100}, {Address: 0x8600}, {Address: 0x18100, M: 1}}
	got := callbackTestRoots(t, r, args...)
	if len(got) != 2 || got[0].Target.Address != 0x18400 || got[1].Target.Address != 0x18700 || got[1].Kind != "staged-field" {
		t.Fatalf("fixed copies: %+v", got)
	}
	b[0x609]++
	got = callbackTestRoots(t, r, args...)
	if len(got) != 1 || got[0].Target.Address != 0x18400 {
		t.Fatalf("wrong source offset: %+v", got)
	}
}

func TestCallbackRecordROMCopies(t *testing.T) {
	for _, stride := range []int{4, 6} {
		b := make(rom.Image, 0x10000)
		// Push and transfer without restoring M. A target must only get M0 X0.
		copy(b, []byte{0xb5, 0x36, 0x48, 0xc2, 0x20, 0xb5, 0x34, 0x3a, 0x48, 0x6b})
		ops := []byte{0x29, 3, 0} // four possible selectors
		if stride == 4 {
			ops = append(ops, 0x0a, 0x0a)
		} else {
			ops = append(ops, 0x85, 0x67, 0x0a, 0x18, 0x65, 0x67, 0x0a)
		}
		ops = append(ops, 0xaa, 0xbf, 0, 0x84, 0, 0x99, 0x34, 0, 0xe2, 0x20, 0xbf, 2, 0x84, 0, 0x99, 0x36, 0, 0x6b)
		copy(b[0x200:], ops)
		for j := 0; j < 5; j++ {
			copy(b[0x400+j*stride:], []byte{byte(j), 0x92, 1})
		}
		r := &repository{image: b}
		args := []decoder.Variant{{Address: 0x8000, M: 1}, {Address: 0x8200}}
		got := callbackTestRoots(t, r, args...)
		if len(got) != 4 {
			t.Fatalf("stride %d prefix: %+v", stride, got)
		}
		for i, v := range got {
			want := decoder.Variant{Address: 0x19200 + uint32(i)}
			if v.Source != uint32(0x8400+i*stride) || v.Kind != "record-field" || v.Target != want {
				t.Fatalf("stride %d target %d: %+v", stride, i, v)
			}
		}
		entry := 0x400 + stride
		b[entry+1] = 0
		if got := callbackTestRoots(t, r, args...); len(got) != 1 {
			t.Fatalf("crossed bad record: %+v", got)
		}
		b[entry+1] = 0x92
		r.allDataRegions = []decoder.DataRegion{{Bank: 0, Start: 0x8400, End: uint16(0x8400 + stride + 1)}}
		if got := callbackTestRoots(t, r, args...); len(got) != 1 {
			t.Fatalf("partial record: %+v", got)
		}
		r.allDataRegions = nil
		r.names = map[uint32]string{uint32(0x8400 + stride + 3): "Code"}
		if got := callbackTestRoots(t, r, args...); len(got) != 2 {
			t.Fatalf("expected last triple without padding, got %+v", got)
		}
		r.names = nil
		b[0x200+len(ops)-7]++
		if got := callbackTestRoots(t, r, args...); len(got) != 0 {
			t.Fatalf("wrong record bank offset: %+v", got)
		}
	}
}

func TestCallbackRecordSelector(t *testing.T) {
	b := selectorFixture()
	copy(b, []byte{0xa9, 4, 0x22, 0, 0x81, 1, 0xa9, 6, 0x22, 0, 0x81, 1, 0x6b})
	for i := 1; i <= 4; i++ {
		copy(b[0x300+i*6:], []byte{byte(i), 0x82, 1})
	}
	r := &repository{image: b}
	args := []decoder.Variant{{Address: 0x8000, M: 1}, {Address: 0x18100, M: 1}}
	got := callbackTestRoots(t, r, args...)
	if len(got) != 3 || got[0].Target != (decoder.Variant{Address: 0x18201, M: 1}) || got[2].Source != 0x8312 || got[0].Kind != "record-selector" {
		t.Fatalf("selector evidence: %+v", got)
	}
	for _, sel := range []byte{1, 4, 8, 0x60} {
		b[7] = sel
		if got := callbackTestRoots(t, r, args...); len(got) != 0 {
			t.Fatalf("unsafe selector %x: %+v", sel, got)
		}
	}
}
