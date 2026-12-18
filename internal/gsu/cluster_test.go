package gsu

import (
	"maps"
	"testing"
)

// Exercise the affinity pass independently of rotation and index density.
func clusterProgram(t *testing.T, code map[uint32][]byte, hooks ...uint32) *Program {
	t.Helper()
	image := make([]byte, 65536)
	var entries []uint32
	for pc, ops := range code {
		copy(image[(pc>>16)*32768+(pc&32767):], ops)
		entries = append(entries, pc)
	}
	p, err := Compile(image, entries, 128, hooks...)
	if err != nil {
		t.Fatal(err)
	}
	p.bias = 0
	return p
}

func TestClusterDisjointCuts(t *testing.T) {
	p := clusterProgram(t, map[uint32][]byte{
		0x83fd: {0x05, 1, 1, 0x05, 0xfb, 1},          // BRA across the boundary and back
		0x8100: {0x94, 0xff, 0, 0x90, 1, 0xd2, 0xd3}, // conflicts with loop
		0x9000: {0xd2, 0xd3},
		0xa000: {0x94, 0xff, 0, 0x90, 1, 0xd2, 0xd3},
	})
	want := map[uint32]uint32{
		p.dispatch(0x8400): p.dispatch(0x83fd),
		p.dispatch(0xa000): p.dispatch(0x9000),
	}
	if got := p.clusterPages(nil); !maps.Equal(got, want) {
		t.Fatalf("got %x want %x", got, want)
	}
}

func TestClusterLink(t *testing.T) {
	for _, tc := range []struct {
		name       string
		link, slot byte
		hooks      []uint32
		want       bool
	}{
		{"valid", 0x94, 1, nil, true},
		{"no link", 1, 1, nil, false},
		{"wrong return offset", 0x93, 1, nil, false},
		{"modified link register", 0x94, 0xdb, nil, false},
		{"hooked target", 0x94, 1, []uint32{0x9010}, false},
		{"hooked continuation", 0x94, 1, []uint32{0x8015}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := clusterProgram(t, map[uint32][]byte{
				0x8010: {tc.link, 0xff, 0x10, 0x90, tc.slot, 0xd2, 0xd3},
				0x9010: {0xd2, 0xd3},
			}, tc.hooks...)
			owners := p.clusterPages(nil)
			if (len(owners) != 0) != tc.want || tc.want && owners[p.dispatch(0x9010)] != p.dispatch(0x8010) {
				t.Fatalf("unexpected owners %x", owners)
			}
		})
	}
}

func TestClusterTie(t *testing.T) {
	p := clusterProgram(t, map[uint32][]byte{
		0x8100: {0x94, 0xff, 0, 0xa0, 1, 0xd2, 0xd3},
		0x8200: {0x94, 0xff, 0, 0x90, 1, 0xd2, 0xd3},
		0x9000: {0xd2, 0xd3},
		0xa000: {0xd2, 0xd3},
	})
	want := map[uint32]uint32{p.dispatch(0x9000): p.dispatch(0x8100)}
	for range 10 {
		if got := p.clusterPages(nil); !maps.Equal(got, want) {
			t.Fatalf("unstable matching %x", got)
		}
	}
}

func TestClusterLoopPrediction(t *testing.T) {
	p := clusterProgram(t, map[uint32][]byte{
		0x82fd: {0x05, 1, 1, 0x3c, 1}, // BRA to LOOP on the next rotated page
	})
	p.bias = 256
	if got := p.clusterPages(nil); len(got) != 0 {
		t.Fatalf("missing R13 prediction created a pair %x", got)
	}
	want := map[uint32]uint32{p.dispatch(0x8300): p.dispatch(0x82fd)}
	if got := p.clusterPages(map[uint32]bool{0x82fd: true}); !maps.Equal(got, want) {
		t.Fatalf("rotated prediction got %x want %x", got, want)
	}
}

func TestClusterByteTarget(t *testing.T) {
	p := clusterProgram(t, map[uint32][]byte{
		0x9010: {0x93, 0xaf, 0x90, 1, 0xd2, 0xd3}, // signed IBT R15, -112
		0xff90: {0xd2, 0xd3},
	})
	want := map[uint32]uint32{p.dispatch(0xff90): p.dispatch(0x9010)}
	if got := p.clusterPages(nil); !maps.Equal(got, want) {
		t.Fatalf("got %x want %x", got, want)
	}
}

func TestClusterMixedBank(t *testing.T) {
	p := clusterProgram(t, map[uint32][]byte{
		0xff10:  {0x94, 0xff, 0, 0x90, 1, 0xd2, 0xd3},
		0x9000:  {0xd2, 0xd3},
		0x10000: {0xd2, 0xd3},
	})
	if len(p.clusterPages(nil)) != 1 {
		t.Fatal("unrotated LINK was not eligible")
	}
	p.bias = 256
	if got := p.clusterPages(nil); len(got) != 0 {
		t.Fatalf("merged slot spanning program banks %x", got)
	}
}
