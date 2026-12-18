package regen

import (
	"slices"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/config"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestCommandStreamsIndexed(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(*repository)
		want   int
	}{
		{"indexed", nil, 2},
		{"overridden dispatch", func(r *repository) {
			r.nativeReturnBarriers = append(r.nativeReturnBarriers, [2]uint32{0x820f, 0x820f})
		}, 0},
		{"fixed header", func(r *repository) {
			copy(r.image, []byte{0xaf, 2, 0x83, 0, 0x8d, 0x28, 1, 0xc2, 0x20, 0xaf, 0, 0x83, 0, 0xaa, 0x22, 0, 0x82, 0, 0x6b})
			copy(r.image[0x300:], []byte{0x10, 0, 1})
		}, 2},
		{"not the dispatcher", func(r *repository) {
			copy(r.image, []byte{0xaf, 2, 0x83, 0, 0x8d, 0x28, 1, 0xc2, 0x20, 0xaf, 0, 0x83, 0, 0xaa, 0x22, 0, 0x87, 0, 0x6b})
			copy(r.image[0x300:], []byte{0x10, 0, 1})
		}, 0},
		{"no literal bank", func(r *repository) { r.image[6]++ }, 0},
		{"different bank read", func(r *repository) { r.image[0x115]++ }, 0},
		{"unknown advance", func(r *repository) { r.image[0x181] = 0xca }, 1},
		{"data barrier", func(r *repository) { r.allDataRegions = []decoder.DataRegion{{Bank: 1, Start: 0xc021, End: 0xc022}} }, 1},
		{"unknown return", func(r *repository) { r.image[0xc026] = 0xea }, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := make(rom.Image, 0x10000)
			copy(b, []byte{0xa9, 1, 0xa2, 0x10, 0, 0x8d, 0x28, 1, 0x8e, 0x11, 2, 0x6b}) // literal bank and cursor
			copy(b[0x100:], []byte{
				0xbb, 0x8a, 0x18, 0x69, 0, 0xc0, 0xaa, 0xe2, 0x20, // X = Y + base
				0xa9, 0, 0x48, 0xab, // DB=0
				0xa9, 0, 0x48, 0xa0, 0xff, 0x81, 0x5a, // resume at dispatcher
				0xad, 0x28, 1, 0x48, 0xda, 0x6b, // push stream bank and X
			})
			copy(b[0x180:], []byte{0xbb, 0xe8, 0xe8, 0xe8, 0x4c, 0, 0x82}) // command length 3
			copy(b[0x200:], []byte{0xad, 0x28, 1, 0x48, 0xab, 0xc2, 0x20, 0xbd, 0, 0xc0, 0x29, 0xff, 0, 0x9b, 0xaa, 0x7c, 0x20, 0x82})
			copy(b[0x220:], []byte{0x80, 0x81, 0, 0x81})
			copy(b[0xc010:], []byte{0, 0x33, 0xf0, 2, 0xa2, 0x30, 0, 0x6b})                // nonlocal resume requires proven boundary
			copy(b[0xc020:], []byte{2, 0xd0, 4, 0xa2, 0x2b, 0, 0x6b, 0xa2, 0x30, 0, 0x6b}) // one local, one nonlocal
			b[0xc030] = 7                                                                  // unknown command
			copy(b[0xc040:], []byte{2, 0xa2, 0x44, 0, 0x6b})                               // points to the RTL itself
			cfg := &config.Config{IndirectDispatch: []config.IndirectDispatch{{SitePC: 0x820f, IndexReg: "X", Count: 2}}}
			r := &repository{image: b, byBank: map[byte]*bankState{0: {ID: 0, Config: cfg}}, nativeReturnBarriers: nativeReturnConfigBarriers(0, cfg)}
			if tt.mutate != nil {
				tt.mutate(r)
			}
			g, err := decoder.DecodeFunction(b, 0, 0x8200, 1, 0, decoder.Options{SiblingEntryPCs: map[uint16]struct{}{0x8100: {}}, IndirectDispatch: map[uint32]decoder.DispatchAuth{0x820f: {Count: 2, IndexReg: "X"}}})
			if err != nil {
				t.Fatal(err)
			}
			h := pushedDecode(t, r, 0, 0x8000, 1, 0)
			got, unknown := discoverCommandStreams(r, []*decoder.Graph{g, h, pushedDecode(t, r, 0, 0x8100, 0, 0)}, nil)
			if len(got) != tt.want {
				t.Fatalf("roots %+v notes %v", got, unknown)
			}
			if tt.mutate == nil {
				if got[0].Target != (decoder.Variant{Address: 0x01c014, M: 1}) || got[1].Target != (decoder.Variant{Address: 0x01c021, M: 1}) || got[1].Kind != "inline-index" {
					t.Fatalf("wrong roots %+v", got)
				}
				if !slices.ContainsFunc(unknown, func(s string) bool { return strings.Contains(s, "command $07") }) {
					t.Fatalf("missing unknown %v", unknown)
				}
			}
		})
	}
}

func TestCommandStreamsField(t *testing.T) {
	b := make(rom.Image, 0x10000)
	for i := range b {
		b[i] = 0xff
	}
	copy(b, []byte{0xb4, 0x38, 0xda, 0xbb, 0xbf, 0x10, 0x98, 1, 0xfa, 0x6b})
	copy(b[0x100:], []byte{
		0xda, 0x8b, 0x08, 0xa9, 0, 0x48, 0xf4, 0x17, 0x81, // save X, DB and P. Local return
		0xa9, 1, 0x48, 0xc2, 0x20, 0xb5, 0x38, 0x18, 0x69, 0x10, 0x98, 0x48, 0xe2, 0x20, 0x6b,
	})

	copy(b[0x9810:], []byte{0, 0xc2, 0x20, 0xa9, 7, 0, 0x6b})
	copy(b[0x9820:], []byte{0, 0xc2, 0x20, 0xa9, 0x18, 0, 0x6b}) // not a boundary
	r := &repository{image: b}
	tables := []pushedTable{{Entry: 0x8000, Stream: true, ReadPC: 0x8004, Targets: []decoder.Variant{{Address: 0x8100, M: 1}}}}
	graphs := []*decoder.Graph{pushedDecode(t, r, 0, 0x8000, 1, 0), pushedDecode(t, r, 0, 0x8100, 1, 0)}
	got, _ := discoverCommandStreams(r, graphs, tables)
	if len(got) != 1 || got[0].Target != (decoder.Variant{Address: 0x019811, M: 1}) || got[0].Kind != "inline-offset" {
		t.Fatalf("roots %+v", got)
	}
	b[0x10f]++
	graphs[1] = pushedDecode(t, r, 0, 0x8100, 1, 0)
	if got, _ := discoverCommandStreams(r, graphs, tables); len(got) != 0 {
		t.Fatalf("matched unrelated cursor: %+v", got)
	}
}

func TestCommandStreamsCallback(t *testing.T) {
	b := make(rom.Image, 0x10000)
	copy(b, []byte{0xb4, 0x38, 0xda, 0xbb, 0xbf, 0x10, 0x98, 1, 0xfa, 0x6b})
	copy(b[0x100:], []byte{
		0xc2, 0x20, 0x20, 0, 0x82, 0x95, 0x40,
		0xe2, 0x20, 0x20, 0, 0x83, 0x95, 0x42, 0x6b,
	})
	for i, off := range []byte{0x13, 0x15} {
		copy(b[0x200+i*0x100:], []byte{0xda, 0x5a, 0xb4, 0x38, 0xbb, 0xbf, off, 0x98, 1, 0x7a, 0xfa, 0x60})
	}
	// A separate consumer has to dispatch from those fields with RTL.
	copy(b[0x400:], []byte{0xb5, 0x42, 0x48, 0xc2, 0x20, 0xb5, 0x40, 0x3a, 0x48, 0xe2, 0x20, 0x6b})
	copy(b[0x500:], []byte{0xc2, 0x20, 0xa9, 0x30, 0, 0x95, 0x38, 0x6b}) // target initializes a new cursor
	copy(b[0x600:], []byte{0x6b})                                        // arbitrary valid code is insufficient
	copy(b[0x9810:], []byte{1, 0, 0, 0, 0x85, 0, 1, 0, 0, 0, 0x86, 0})
	r := &repository{image: b}
	tables := []pushedTable{{Entry: 0x8000, Stream: true, ReadPC: 0x8004, Targets: []decoder.Variant{{}, {Address: 0x8100, M: 1}}}}
	graphs := []*decoder.Graph{pushedDecode(t, r, 0, 0x8000, 1, 0), pushedDecode(t, r, 0, 0x8100, 1, 0), pushedDecode(t, r, 0, 0x8200, 0, 0), pushedDecode(t, r, 0, 0x8300, 1, 0)}
	if got, _ := discoverCommandStreams(r, graphs, tables); len(got) != 0 {
		t.Fatalf("matched without field reader: %+v", got)
	}
	graphs = append(graphs, pushedDecode(t, r, 0, 0x8400, 1, 0))
	got, _ := discoverCommandStreams(r, graphs, tables)
	if len(got) != 1 || got[0].Target != (decoder.Variant{Address: 0x8500, M: 1}) || got[0].Source != 0x019810 || got[0].Kind != "stream-callback" {
		t.Fatalf("roots %+v", got)
	}
}

func TestCommandStreamsNested(t *testing.T) {
	// A cursor moved between banks, then through a preserving subroutine and
	// past a 24-bit field operand to a stacked far call.
	for _, tt := range []struct {
		name   string
		mutate func(rom.Image)
		roots  int
	}{
		{"nested", nil, 2},
		{"bank loaded from unrelated byte", func(b rom.Image) { b[0x104]++ }, 0},
		{"unrooted bank transfer", func(b rom.Image) { b[0x4010] = 0xff }, 0},
		{"unbalanced helper", func(b rom.Image) { b[0x404] = 0xea }, 0},
		{"wrong field pair", func(b rom.Image) { b[0x20e]++ }, 1},
		{"wrong continuation", func(b rom.Image) { b[0x308]++ }, 1},
		{"wrong operand bank", func(b rom.Image) { b[0x30c]++ }, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := make(rom.Image, 0x10000)
			b[0x500] = 0x60
			copy(b[0x100:], []byte{
				0xbb, 0xe2, 0x20, 0xbd, 3, 0xc0, 0x8d, 0x35, 2, 0xc2, 0x20, 0xbd, 1, 0xc0, 0xaa, 0x4c, 0, 0x85,
			})
			copy(b[0x200:], []byte{
				0xbb, 0x20, 0, 0x84, 0xbd, 1, 0xc0, 0x99, 0x44, 0, 0xbd, 2, 0xc0, 0x99, 0x45, 0,
				0x8a, 0x18, 0x69, 4, 0, 0xaa, 0x4c, 0, 0x85,
			})
			copy(b[0x300:], []byte{
				0xbb, 0xda, 0xe2, 0x20, 0xa9, 0, 0x48, 0xa0, 0x13, 0x83, 0x5a, 0xbd, 3, 0xc0, 0x48, 0xbc, 1, 0xc0, 0x5a, 0x6b,
			})
			copy(b[0x400:], []byte{0xda, 0xa2, 0, 0, 0xfa, 0x60})
			copy(b[0x4010:], []byte{2, 0x20, 0, 1})
			copy(b[0xc020:], []byte{4, 0, 0x92, 0, 6, 0xff, 0x93, 0})
			// A valid-looking pointer at another location is not a command boundary.
			copy(b[0xc060:], []byte{6, 0, 0x95, 0})
			if tt.mutate != nil {
				tt.mutate(b)
			}
			r := &repository{image: b}
			c := commandStream{repo: r, indexed: true, base: 0xc000, dispatch: 0x8500, slot: 0x235, banks: map[byte][]uint16{0: {0x10}}, handlers: map[byte]pushedPath{}}
			entries := map[decoder.DecodeKey]*decoder.Graph{}
			for i := 1; i <= 4; i++ {
				g := pushedDecode(t, r, 0, uint16(0x8000+0x100*i), 0, 0)
				entries[g.Entry] = g
				if i < 4 {
					c.handlers[byte(i*2)] = pushedPath{r, g, g.Entry}
				}
			}
			if tt.mutate == nil {
				if fx := c.indexedEffects(6, c.handlers[6], entries, nil); fx.step != 0 {
					t.Fatalf("assumed return %+v", fx)
				}
				copy(b[0x314:], []byte{0xc2, 0x30, 0xfa, 0xe8, 0xe8, 0xe8, 0xe8, 0x4c, 0, 0x85})
				resume := pushedDecode(t, r, 0, 0x8314, 1, 0)
				entries[resume.Entry] = resume
				if fx := c.indexedEffects(6, c.handlers[6], entries, nil); fx.step != 4 {
					t.Fatalf("lost saved cursor %+v", fx)
				}
			}
			fields := []decoder.RTLCallbackField{{Base: 0x44, RTL: decoder.DecodeKey{PC: 0x8900, M: 1}}}
			got, notes := c.scan(entries, fields)
			if len(got) != tt.roots {
				t.Fatalf("got %+v notes %v", got, notes)
			}
			if tt.mutate == nil {
				if got[0].Kind != "stream-field" || got[0].Target != (decoder.Variant{Address: 0x9200, M: 1}) || got[0].Source != 0x1c020 ||
					got[1].Kind != "stream-call" || got[1].Target != (decoder.Variant{Address: 0x9400, M: 1}) || got[1].Source != 0x1c024 {
					t.Fatalf("wrong targets %+v", got)
				}
			}
		})
	}
}

func TestCommandStreamsOpcodeAdvance(t *testing.T) {
	b := make(rom.Image, 0x8000)
	b[0x500] = 0x60
	copy(b, []byte{0x8e, 0x22, 3, 0x22, 0, 0x85, 0, 0x6b})            // save X before calling
	copy(b[0x100:], []byte{0xbb, 0x20, 0, 0x82, 0x8e, 0x22, 3, 0x60}) // restore cursor, advance and yield
	copy(b[0x200:], []byte{
		0xbd, 0, 0xc0, 0x29, 0xff, 0, 0xc9, 4, 0, 0xf0, 2, // BEQ selects the shorter command
		0xe8, 0xe8, 0xe8, 0xe8, 0x60,
	})
	r := &repository{image: b}
	c := commandStream{repo: r, indexed: true, base: 0xc000, slot: 0x31, dispatch: 0x8500}
	decode := func(at uint16) pushedPath {
		g := pushedDecode(t, r, 0, at, 0, 0)
		return pushedPath{r, g, g.Entry}
	}
	entries := map[decoder.DecodeKey]*decoder.Graph{}
	h := decode(0x8200)
	entries[h.k] = h.g
	p := decode(0x8100)
	if fx := c.indexedEffects(2, p, entries, nil); fx.step != 0 {
		t.Fatalf("trusted unrelated STX %+v", fx)
	}
	c.source(decode(0x8000), entries)
	for op, want := range map[byte]uint32{2: 4, 4: 2} {
		if fx := c.indexedEffects(op, p, entries, nil); fx.step != want {
			t.Fatalf("op %d want %d got %+v", op, want, fx)
		}
	}
	b[0x201]++ // tests an operand instead, so both outcomes must be considered
	entries[h.k] = decode(0x8200).g
	if fx := c.indexedEffects(4, p, entries, nil); fx.step != 0 {
		t.Fatalf("guessed opcode %+v", fx)
	}
}

func TestCommandStreamsLiteralReturn(t *testing.T) {
	b := make(rom.Image, 0x8000)
	b[0x500] = 0x60
	copy(b[0x100:], []byte{
		0xbb, 0xac, 0x20, 3, 0x8a, 0x99, 0, 2, 0xe2, 0x20, 0xad, 0x41, 3, 0x99, 2, 2, // save cursor and bank
		0xc2, 0x20, 0xc8, 0xc8, 0xc8, 0x8c, 0x20, 3, // point past the record
		0xe2, 0x20, 0xbd, 3, 0xc0, 0x8d, 0x41, 3, 0xc2, 0x20, 0xbd, 1, 0xc0, 0xaa, 0xee, 0x32, 3, 0x4c, 0, 0x85,
	})
	copy(b[0x200:], []byte{
		0xbb, 0xac, 0x20, 3, 0x88, 0xe2, 0x20, 0xb9, 0, 2, 0x8d, 0x41, 3, // pop bank
		0xc2, 0x20, 0x88, 0x88, 0xbe, 0, 2, 0x8c, 0x20, 3, // pop cursor
		0xe8, 0xe8, 0xe8, 0xe8, 0xe8, 0xce, 0x32, 3, 0x4c, 0, 0x85, // deliberately 5, not pointer width + opcode
	})
	r := &repository{image: b}
	c := commandStream{repo: r, indexed: true, base: 0xc000, slot: 0x341, dispatch: 0x8500, handlers: map[byte]pushedPath{}}
	decode := func(at uint16) pushedPath {
		g := pushedDecode(t, r, 0, at, 0, 0)
		return pushedPath{r, g, g.Entry}
	}
	p := decode(0x8100)
	c.handlers[0] = p
	fx := c.indexedEffects(0, p, nil, nil)
	if !fx.far || fx.jump != 1 || c.nestedAdvance(p, fx.jump) != 0 {
		t.Fatalf("unpaired jump %+v", fx)
	}
	c.handlers[2] = decode(0x8200)
	if n := c.nestedAdvance(p, fx.jump); n != 5 {
		t.Fatalf("expected return advance 5, got %d", n)
	}
	b[0x212]++ // different base for the cursor
	c.handlers[2] = decode(0x8200)
	if n := c.nestedAdvance(p, fx.jump); n != 0 {
		t.Fatalf("unrelated return matched %d", n)
	}
}

func TestCommandStreamsOpenAdvance(t *testing.T) {
	b := make(rom.Image, 0x8000)
	b[0x500] = 0x60
	copy(b[0x100:], []byte{
		0xf0, 5, // BEQ skips the unresolved nested call
		0x5a, 0x20, 0, 0x82, 0x7a,
		0x98, 0x18, 0x69, 3, 0, 0xaa, 0x4c, 0, 0x85, // X = Y + 3, then dispatch
	})
	copy(b[0x200:], []byte{0x20, 0, 0x83, 0x60})
	copy(b[0x4030:], []byte{2, 0x19, 0x23, 0x27})
	r := &repository{image: b}
	h := pushedDecode(t, r, 0, 0x8200, 0, 0)
	entries := map[decoder.DecodeKey]*decoder.Graph{h.Entry: h}
	for _, bypass := range []bool{true, false} {
		if !bypass {
			b[0x100], b[0x101] = 0xea, 0xea
		}
		g := pushedDecode(t, r, 0, 0x8100, 0, 0)
		c := commandStream{repo: r, indexed: true, base: 0xc000, dispatch: 0x8500, slot: 0x235, banks: map[byte][]uint16{0: {0x30}}, handlers: map[byte]pushedPath{2: {r, g, g.Entry}}}
		fx := c.indexedEffects(2, c.handlers[2], entries, nil)
		if !fx.partial || (fx.step == 3) != bypass || !bypass && fx.step != 0 {
			t.Fatalf("bypass=%t effects=%+v", bypass, fx)
		}
		_, notes := c.scan(entries, nil)
		has := func(needle string) bool {
			return slices.ContainsFunc(notes, func(note string) bool { return strings.Contains(note, needle) })
		}
		if !has("command $02") || has("unresolved call") != bypass || has("command $27") != bypass {
			t.Fatalf("bypass=%t notes=%v", bypass, notes)
		}
	}
}
