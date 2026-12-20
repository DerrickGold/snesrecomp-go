package decoder

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestBankEndInstructionFetch(t *testing.T) {
	// The physical byte following $00:ffff belongs to $01:8000, not
	// $00:0000. Test both a populated neighbor and physical EOF.
	for _, size := range []int{0x8000, 0x10000} {
		image := make(rom.Image, size)
		if len(image) > 0x8000 {
			image[0x8000] = 0x7f
		}
		for _, op := range []byte{0x00, 0x02, 0xa9, 0xef, 0x80} {
			image[0x7fff] = op
			for mx := uint8(0); mx < 4; mx++ {
				g, err := DecodeFunction(image, 0, 0xffff, mx>>1, mx&1, Options{})
				if err != nil || len(g.Order) != 0 || len(g.UnmappedFetches) != 1 || g.UnmappedFetches[0] != g.Entry {
					t.Fatalf("size=%d op=%02x mx=%d: graph=%v err=%v", size, op, mx, g, err)
				}
				if decodeCandidate(nil, image, 0, 0xffff, mx>>1, mx&1) != nil {
					t.Fatalf("speculative fetch for %02x", op)
				}
			}
		}
		image[0x7ffe], image[0x7fff] = 0xa9, 0x60
		if mappedPadding(nil, image, 0, 0xffff) || !brkContinuationLooksValid(nil, image, 0, 0xffff, 1, 1) {
			t.Fatal("last-byte RTS rejected by dispatch discovery")
		}
		for m := uint8(0); m < 2; m++ {
			g, err := DecodeFunction(image, 0, 0xfffe, m, 0, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if m == 0 && len(g.UnmappedFetches) != 1 {
				t.Fatal("16-bit immediate wrapped into unmapped memory")
			}
			if m == 1 && (len(g.Order) != 1 || g.Instructions[g.Entry].Instruction.Operand != 0x60 || g.Instructions[g.Entry].Successors[0].PC != 0) {
				t.Fatal("narrow immediate lost its exact bank-end fallthrough")
			}
		}
		g, err := DecodeFunction(image, 0, 0xffff, 1, 1, Options{})
		if err != nil || len(g.Order) != 1 || g.Instructions[g.Entry].Instruction.Mnemonic != "RTS" {
			t.Fatal("last-byte RTS was lost", err)
		}
	}
}

func TestMappedProgramBankWrap(t *testing.T) {
	image := make(rom.Image, 0x20000)
	copy(image[0xffc0:], "SYNTHETIC HIROM TEST  ")
	image[0xffd5], image[0xffd6] = 0x31, 2
	image[0xffdc], image[0xffdd] = 0xff, 0xff
	image[0xfffc], image[0xfffd] = 0, 0x81
	// Four-byte LDA long. At the first wrap physical bank 1 contains a
	// different operand, and at the second the opcode is the final ROM byte.
	for j := 0; j < 2; j++ {
		bank := byte(0xc0 + j)
		off := j << 16
		copy(image[off:], []byte{0x56, 0x34, 0x12, 0x60})
		image[off+0xffff] = 0xff
		if mappedPadding(nil, image, bank, 0xffff) {
			t.Fatal("wrapped SBC long,X misclassified as padding")
		}
		image[off+0xffff] = 0xaf
		g, err := DecodeFunction(image, bank, 0xffff, 1, 1, Options{})
		if err != nil || len(g.Order) != 2 {
			t.Fatalf("bank %02x err=%v graph=%v", bank, err, g)
		}
		d := g.Instructions[g.Entry]
		if !d.Instruction.WrappedFetch || d.Instruction.Operand != 0x123456 || d.Successors[0].PC != Address24(bank, 3) {
			t.Fatalf("wrong operand or continuation: %+v %+v", d.Instruction, d.Successors)
		}
		// A branch uses PC after the wrapped operand and retains PB.
		image[off+0xffff], image[off] = 0x80, 2
		branch := decodeCandidate(nil, image, bank, 0xffff, 1, 1)
		if branch == nil || branch.Operand != 3 || !branch.WrappedFetch {
			t.Fatalf("wrapped BRA: %+v", branch)
		}
	}
}

func TestWrappedOperandInDeclaredCode(t *testing.T) {
	image := make(rom.Image, 0x8000)
	image[0x7fff] = 0xa9
	copy(image, []byte{0x12, 0x34, 0x60})
	for _, n := range []int{1, 3} {
		code, err := rom.NewCodeMap(image, false, []rom.Relocation{{Source: 0x008000, Destination: 0x000000, Length: n}})
		if err != nil {
			t.Fatal(err)
		}
		g, err := DecodeFunction(image, 0, 0xffff, 0, 0, Options{Code: code})
		if err != nil {
			t.Fatal(err)
		}
		if n == 1 && (len(g.Order) != 0 || len(g.UnmappedFetches) != 1) {
			t.Fatal("partially mapped immediate admitted")
		}
		if n == 3 && (len(g.Order) != 2 || g.Instructions[g.Entry].Instruction.Operand != 0x3412) {
			t.Fatal("missing declared operand")
		}
	}
}

func TestProgramBankWrapFoldedEdge(t *testing.T) {
	image := make(rom.Image, 0x10000)
	for _, a := range []byte{0, 1} {
		copy(image[0x7ffa:], []byte{0xa9, a, 0xd0, 1, 0x60, 0xef}) // LDA #a / BNE to unmapped SBC / RTS
		g, err := DecodeFunction(image, 0, 0xfffa, 1, 1, Options{})
		if err != nil || len(g.ConstantZFolds) != 1 || len(g.UnmappedFetches) != int(a) {
			t.Fatalf("A=%d: graph=%v err=%v", a, g, err)
		}
	}
}
