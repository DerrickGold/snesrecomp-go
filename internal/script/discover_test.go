package script

import (
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// Build small wide post-prune programs without data-region hints. Data
// records named here are intentionally never added as executable entries.
type discoveryFixture struct {
	t     *testing.T
	p     *Program
	image rom.Image
}

func newDiscoveryFixture(t *testing.T) discoveryFixture {
	return discoveryFixture{t, New(0x80), make(rom.Image, 0x8000)}
}
func (f discoveryFixture) add(pc uint16, code ...byte) {
	f.t.Helper()
	q := planner{Program: f.p, image: f.image}
	f.p.Entries[pc] = nil
	copy(f.image[pc-0x8000:], code)
	for end := int(pc) + len(code); int(pc) < end; {
		i := q.decode(pc, 0)
		if i == nil {
			f.t.Fatalf("invalid instruction at %04x", pc)
		}
		f.p.Nodes[pc] = i
		pc += uint16(i.Length)
	}
}
func (f discoveryFixture) put(pc uint16, values ...uint16) {
	for j, w := range values {
		pos := int(pc) - 0x8000 + 2*j
		f.image[pos], f.image[pos+1] = byte(w), byte(w>>8)
	}
}

func TestDiscoverHeadsSiteSources(t *testing.T) {
	f := newDiscoveryFixture(t)
	// LDX #odd cursor; PHY; JSR (0,X). Entry is deliberately opaque.
	f.add(0x8100, 0xa2, 0x11, 0x90, 0x5a, 0xfc, 0, 0, 0x60)
	f.add(0x8300, 0x60)
	hook := []string{"hle_func_if:Draw:Ready:source"}
	f.p.Entries[0x8300] = slices.Clone(hook)
	f.put(0x9011, 0x8300)
	// LDX $9200,Y; JSR (0,X). A non-pointer terminates the table.
	f.add(0x8200, 0xbe, 0, 0x92, 0xfc, 0, 0, 0x60)
	f.add(0x8400, 0x60)
	f.add(0x8500, 0x60)
	f.add(0x8600, 0x60)
	f.put(0x9200, 0x9301, 0x9311, 0, 0x9321)
	f.put(0x9301, 0x8500)
	f.put(0x9311, 0x8400)
	f.put(0x9321, 0x8600)
	f.p.Nodes[0x8203].DispatchCandidateEntries = []uint32{0x808600}
	sites := []uint16{0x8203, 0x8104, 0x8203}
	want := []uint16{0x8300, 0x8400, 0x8500}
	if got := f.p.DiscoverHeads(f.image, sites); !slices.Equal(got, want) {
		t.Fatalf("starts %x want %x", got, want)
	}
	if !slices.Equal(sites, []uint16{0x8203, 0x8104, 0x8203}) || !slices.Equal(f.p.Entries[0x8300], hook) {
		t.Fatal("ranking changed caller input or hook obligations")
	}
	if _, err := f.p.plan(f.image, Config{Sites: []uint16{0x8104}, Heads: []uint16{0x8300}}); err == nil {
		t.Fatal("nomination made an opaque hook transparent")
	}
	// A listed slot can only nominate a surviving, matching wide entry.
	delete(f.p.Entries, 0x8400)
	f.p.Nodes[0x8500].M = 1
	if heads := f.p.DiscoverHeads(f.image, sites); !slices.Equal(heads, []uint16{0x8300}) {
		t.Fatalf("stale entry %x", heads)
	}
	f.image[0x300] = 0xea
	if heads := f.p.DiscoverHeads(f.image, sites); len(heads) != 0 {
		t.Fatalf("trusted stale decode: %x", heads)
	}
}
func TestDiscoverHeadsSelectorsAndContinuations(t *testing.T) {
	f := newDiscoveryFixture(t)
	// Object field + header, with no literal or closed target inventory.
	f.add(0x8100, 0xb6, 8, 0xe8, 0xe8, 0xfc, 0, 0, 0x60)
	// TXY; BEQ second; LDX 2,Y; JMP (0,X); second: LDX 4,Y; JMP (0,X).
	f.add(0x8300, 0x9b, 0xf0, 6, 0xbe, 2, 0, 0x7c, 0, 0, 0xbe, 4, 0, 0x7c, 0, 0)
	f.add(0x8400, 0x60)
	f.put(0x9001, 0x8300, 0x9100, 0x9110)
	f.put(0x9100, 0x8400)
	f.put(0x9110, 0x8400)
	// A second selector points into data, not a matching handler.
	f.add(0x8500, 0x9b, 0xbe, 2, 0, 0x7c, 0, 0)
	f.put(0x9051, 0x8500, 0x9130, 0x9132)
	// Conditional callback, restored cursor, then two-byte continuation.
	f.add(0x8700, 0xda, 0xf0, 3, 0x20, 0, 0x84, 0xfa, 0xe8, 0xe8, 0x7c, 0, 0)
	f.put(0x9200, 0x8700, 0x8400)
	f.put(0x9210, 0x8700, 0x8400)
	// A referenced tail handoff with no local indexed transfer.
	f.add(0x8800, 0xda, 0xfa, 0x4c, 0, 0x84)
	f.put(0x9220, 0x8800)
	f.put(0x9300, 0x9220, 0x9220)
	if got := f.p.DiscoverHeads(f.image, []uint16{0x8104}); !slices.Equal(got, []uint16{0x8700, 0x8300, 0x8800}) {
		t.Fatalf("record ranking %x", got)
	}
	p, image, cfg := linkedScriptFixture(t)
	if got := p.DiscoverHeads(image, cfg.Sites); !slices.Equal(got, cfg.Heads) {
		t.Fatalf("missed indexed callback continuation: %x", got)
	}
}
func TestDiscoverHeadsOwnerAndBudget(t *testing.T) {
	f := newDiscoveryFixture(t)
	f.add(0x8100, 0xfc, 0, 0)
	f.add(0x8103, 0xfc, 2, 0, 0x60)
	f.add(0x8107, 0x7c, 0, 0)
	owner := f.p.Nodes[0x8100]
	var want []uint16
	for j := 0; j < maxScriptHeads+3; j++ {
		h := uint16(0x8800 + j*4)
		f.add(h, 0x60)
		f.put(0x9000+uint16(j*2), h)
		owner.DispatchEntries = append(owner.DispatchEntries, 0x800000|uint32(h))
		if j < maxScriptHeads {
			want = append(want, h)
		}
	}
	// Neither a missing record nor a record dominating the whole bank
	// should crowd out the bounded set. Cross-bank claims are not local.
	f.add(0x8200, 0x60)
	f.add(0x8300, 0x60)
	f.add(0x8400, 0x60)
	owner.DispatchEntries = append(owner.DispatchEntries, 0x808200, 0x808300, 0x818400)
	f.put(0x9300, 0x8400)
	for j := 0; j <= maxScriptRecords; j++ {
		f.put(0xa000+uint16(2*j), 0x8200)
	}
	for j := 0; j < 3; j++ {
		slices.Reverse(owner.DispatchEntries)
		if got := f.p.DiscoverHeads(f.image, []uint16{0x8100}); !slices.Equal(got, want) {
			t.Fatalf("unstable result %x", got)
		}
	}
	for _, sites := range [][]uint16{nil, {0x8103}, {0x8107}, {0x8100, 0x8103}, {0x9999}} {
		if got := f.p.DiscoverHeads(f.image, sites); len(got) != 0 {
			t.Fatalf("invalid owner %x admitted: %x", sites, got)
		}
	}
	owner.X = 1
	if got := f.p.DiscoverHeads(f.image, []uint16{0x8100}); len(got) != 0 {
		t.Fatal("accepted narrow X")
	}
}
