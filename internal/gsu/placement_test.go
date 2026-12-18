package gsu

import "testing"

// A co-located R13 definition in the preceding program bank cannot be
// a LOOP target, even when the live 16-bit register has the same value.
func TestDispatchPreservesLoopBank(t *testing.T) {
	image := make([]byte, 65536)
	copy(image[0x7ff0:], []byte{0x2f, 0x1d, 0xd4, 0xd5})
	copy(image[0x8000:], []byte{0x3c, 0x01, 0xd6, 0xd7})
	copy(image[0x3f8:], tailDiamond())
	p, err := Compile(image, []uint32{0xfff0, 0x10000, 0x83f8, 0x9000, 0x9400}, 128)
	if err != nil {
		t.Fatal(err)
	}
	r := p.regions[0x10000]
	if r == nil || p.dispatch(0xfff2) != p.dispatch(0x10000) || p.regions[0xfff2] == nil {
		t.Fatalf("did not exercise a shared group: %+v", p.Report)
	}
	for _, e := range r.edges {
		if e.target>>16 != 1 {
			t.Fatalf("cross-bank LOOP edge to %x", e.target)
		}
	}
}

// Four populated slots meet the density test across a 64-slot range.
// The loop straddles the middle pair. All three alternative alignments
// merge that pair, but leave all 64 slots in the table footprint.
func TestDispatchKeepsIndex(t *testing.T) {
	image := make([]byte, 131072)
	copy(image[0x3f8:], tailDiamond())
	p, err := Compile(image, []uint32{0x4000, 0x83f8, 0x13c00}, 128)
	if err != nil {
		t.Fatal(err)
	}
	if p.Report.DispatchGroups != 4 || p.Report.DispatchSlots != 64 {
		t.Fatalf("dispatch report %+v", p.Report)
	}
	if p.bias != 0 || !p.usesIndex(0) || p.usesIndex(256) || p.usesIndex(512) || p.usesIndex(768) {
		t.Fatalf("lost the indexed dispatcher, bias %d", p.bias)
	}
}
