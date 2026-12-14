package decoder

import (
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
