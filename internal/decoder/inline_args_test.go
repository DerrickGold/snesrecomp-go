package decoder

import "testing"

func TestInlineCallContinuation(t *testing.T) {
	for _, inst := range [][]byte{{0x20, 0x00, 0x82}, {0x22, 0x00, 0x82, 0x00}} {
		image := bank0(map[uint16][]byte{0x8000: append(inst, 0, 0xff, 0x40, 0xe8, 0x60)})
		opts := Options{InlineArgs: map[uint16]uint16{0x8000: 3}, CalleeExitMX: map[Variant]MX{{Address: 0x8200, M: 1, X: 0}: {M: 0, X: 1}}}
		g, err := DecodeFunction(image, 0, 0x8000, 1, 0, opts)
		if err != nil {
			t.Fatal(err)
		}
		start := g.Instructions[g.Entry]
		want := DecodeKey{PC: uint32(0x8000 + len(inst) + 3), M: 0, X: 1}
		if int(start.Instruction.Length) != len(inst) || len(start.Successors) != 1 || start.Successors[0] != want ||
			g.Instructions[want] == nil || len(g.Instructions) != 3 {
			t.Fatalf("call %+v continuation %v, want %v", inst, start.Successors, want)
		}
		ordinary, err := DecodeFunction(image, 0, 0x8000, 1, 0, Options{})
		if err != nil || ordinary.Instructions[ordinary.Entry].Successors[0].PC != want.PC-3 {
			t.Fatalf("default call changed: %v", err)
		}
	}
}

func TestInlineArgsRequireDirectCallInBank(t *testing.T) {
	for _, b := range [][]byte{{0xea}, {0xfc, 0, 0x82}, {0x22, 0, 0x82, 0}} {
		image := bank0(map[uint16][]byte{0xfffb: b})
		if _, err := DecodeFunction(image, 0, 0xfffb, 0, 0, Options{InlineArgs: map[uint16]uint16{0xfffb: 1}}); err == nil {
			t.Errorf("accepted %x", b)
		}
	}
}
