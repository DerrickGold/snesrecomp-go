package decoder

import (
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestGuardedStackJoin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prefix []byte
		allow  bool
	}{
		{"branch store may alias saved X", []byte{0xda, 0xa6, 0x10, 0xd0, 2, 0x95, 4}, true},
		{"branch store before indexed callback", []byte{0xda, 0xa6, 0x10, 0xd0, 2, 0x95, 4, 0xfc, 0, 0}, true},
		{"branch over push", []byte{0xd0, 1, 0xda}, false},
		{"stack reset", []byte{0xda, 0x9a}, false},
		{"mismatched push", []byte{0x5a}, false},
		{"inconsistent depth", []byte{0xda, 0xd0, 1, 0x48}, false},
		{"back edge", []byte{0xda, 0xd0, 0xfe}, false},
		{"call", []byte{0xda, 0x20, 0x00, 0x90}, false},
		{"status barrier", []byte{0xda, 0xc2, 0x10}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			image := make(rom.Image, 0x8000)
			copy(image, append(tc.prefix, 0xfa, 0xe8, 0xe8, 0x7c, 0, 0))
			image[0x1000] = 0x60
			g, err := DecodeFunction(image, 0, 0x8000, 0, 0, Options{MaxInstructions: 64})
			if err != nil {
				t.Fatal(err)
			}
			pull := DecodeKey{PC: 0x8000 + uint32(len(tc.prefix))}
			if g.Instructions[pull] == nil {
				t.Fatal("missing pull")
			}
			trace := newIndexTracer(g, nil)
			if tc.allow && trace.pushed(pull, 64).op != indexUnknown {
				t.Fatal("conditional fact leaked into discovery")
			}
			trace.guardedStack = true
			got := trace.pushed(pull, 64)
			if (got.op == indexEntry && got.reg == "X") != tc.allow {
				t.Fatalf("got %s", got)
			}
		})
	}
}

// One script word selects the handler, the next is a pointer to an
// indexed callback, and the third is the continuation after it returns.
func TestGuardedCallbackContinuation(t *testing.T) {
	image := make(rom.Image, 0x8000)
	copy(image, []byte{0xa2, 0, 0x86, 0xfc, 0, 0, 0x60})
	copy(image[0x600:], []byte{0, 0x87, 0x10, 0x86, 0, 0x89})
	copy(image[0x610:], []byte{0, 0x88})
	// PHX / LDY $02,X / TYX / JSR ($0000,X) / PLX / INX x4 / JMP ($0000,X).
	copy(image[0x700:], []byte{0xda, 0xbc, 2, 0, 0xbb, 0xfc, 0, 0, 0xfa,
		0xe8, 0xe8, 0xe8, 0xe8, 0x7c, 0, 0})
	image[0x800], image[0x900] = 0x60, 0x60
	root, err := DecodeFunction(image, 0, 0x8000, 0, 0, Options{})
	if err != nil {
		t.Fatal(err)
	}
	graphs := []*Graph{root}
	discover := func() []uint32 {
		cache := NewDiscoveryCache()
		scripts := ScanThreadedScripts(image, graphs, nil, 1, cache)
		targets, limits := IndexedDispatchWalkTargets(image, graphs, nil, scripts, 1, cache)
		if len(limits) > 0 {
			t.Fatal(limits)
		}
		return targets
	}
	before := discover()
	want := ScriptLink{Handler: Variant{Address: 0x8700}, Site: Variant{Address: 0x870d},
		Target: Variant{Address: 0x8900}, Position: 0x8600, Next: 0x8604}
	for _, jobs := range []int{1, 4} {
		links := ScriptLinks(image, graphs, nil, jobs)
		if _, ok := links[want]; !ok {
			t.Errorf("missing post-callback jump, got %+v", links)
		}
		for edge := range links {
			if edge.Handler == want.Handler && edge != want {
				t.Errorf("unexpected edge %+v", edge)
			}
		}
	}
	if after := discover(); !slices.Equal(before, after) || !slices.Equal(after, []uint32{0x8700, 0x8800, 0x8900}) {
		t.Fatalf("unexpected discovery before=%x after=%x", before, after)
	}
}

func TestGuardedCallbackStackBarriers(t *testing.T) {
	for _, tc := range []struct {
		name   string
		prefix []byte
		pull   byte
		m, x   uint8
		allow  bool
	}{
		{"wide", []byte{0xda, 0xfc, 0, 0}, 0xfa, 0, 0, true},
		{"nonzero base", []byte{0xda, 0xfc, 0x20, 0}, 0xfa, 0, 0, true},
		{"changed accumulator width", []byte{0xda, 0xfc, 0, 0}, 0xfa, 1, 0, false},
		{"narrow index", []byte{0xda, 0xfc, 0, 0}, 0xfa, 0, 1, false},
		{"different index", []byte{0x5a, 0xfc, 0, 0}, 0x7a, 0, 0, false},
		{"different push", []byte{0x5a, 0xfc, 0, 0}, 0xfa, 0, 0, false},
		{"unbalanced", []byte{0xda, 0x48, 0xfc, 0, 0}, 0xfa, 0, 0, false},
		{"missing push", []byte{0xfc, 0, 0}, 0xfa, 0, 0, false},
		{"non-immediate restore", []byte{0xda, 0xfc, 0, 0, 0xea}, 0xfa, 0, 0, false},
		{"branch into restore", []byte{0xda, 0xd0, 3, 0xfc, 0, 0}, 0xfa, 0, 0, false},
		{"branch over push", []byte{0xd0, 1, 0xda, 0xfc, 0, 0}, 0xfa, 0, 0, false},
		{"two calls", []byte{0xda, 0xfc, 0, 0, 0xfc, 0, 0}, 0xfa, 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			image := make(rom.Image, 0x8000)
			copy(image, append(tc.prefix, tc.pull, 0x60))
			g, err := DecodeFunction(image, 0, 0x8000, 0, 0, Options{MaxInstructions: 64})
			if err != nil {
				t.Fatal(err)
			}
			key := DecodeKey{PC: 0x8000 + uint32(len(tc.prefix)), M: tc.m, X: tc.x}
			if g.Instructions[key] == nil {
				t.Fatal("missing resume")
			}
			tr := newIndexTracer(g, nil)
			tr.guardedStack = true
			v := tr.pushed(key, 64)
			if tc.allow && (v.op != indexEntry || v.reg != "X") || !tc.allow && v.op != indexUnknown {
				t.Fatalf("got %s", v)
			}
		})
	}
}
