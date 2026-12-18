package decoder

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
)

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

func TestInlineArgsForDirectJSR(t *testing.T) {
	image := bank0(map[uint16][]byte{
		0x8000: {
			0x20, 0, 0x82, 0, 0x40, // JSR with two bytes
			0x20, 0, 0x82, 0, // site override
			0x20, 0, 0x82, 0, 0x40, // same target
			0x22, 0, 0x82, 0, // JSL with the same operand
			0x20, 0, 0x83, 0x60, // unrelated JSR, RTS
		},
	})
	opts := Options{
		InlineArgsFor: map[uint16]uint16{0x8200: 2},
		InlineArgs:    map[uint16]uint16{0x8005: 1},
	}
	g, err := DecodeFunction(image, 0, 0x8000, 0, 0, opts)
	if err != nil {
		t.Fatal(err)
	}
	at := g.Entry
	for _, pc := range []uint32{0x8005, 0x8009, 0x800e, 0x8012, 0x8015} {
		d := g.Instructions[at]
		if d == nil || len(d.Successors) != 1 || d.Successors[0].PC != pc || (d.Instruction.Opcode == 0x20 && d.Instruction.Length != 3) {
			t.Fatalf("wrong call or continuation at %04x: %+v, want %04x", at.PC, d, pc)
		}
		at = d.Successors[0]
	}
	if len(g.Instructions) != 6 {
		t.Fatalf("decoded argument data: %v", g.Order)
	}
	if _, ok := opts.inlineArgBytes(&cpu65816.Instruction{Opcode: 0xfc, Operand: 0x8200}); ok {
		t.Fatal("JSR (abs,X) inherited the callee contract")
	}
}

func TestInlineArgsForRejectsInvalidResume(t *testing.T) {
	image := bank0(map[uint16][]byte{0xfffb: {0x20, 0, 0x82}})
	for _, n := range []uint16{0, 2} {
		if _, err := DecodeFunction(image, 0, 0xfffb, 0, 0, Options{InlineArgsFor: map[uint16]uint16{0x8200: n}}); err == nil {
			t.Fatalf("accepted invalid byte count %d at bank boundary", n)
		}
	}
}
