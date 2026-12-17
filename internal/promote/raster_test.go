package promote

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
)

func TestRasterShape(t *testing.T) {
	id := 0
	ins := func(name string, mode cpu65816.AddressingMode, offset uint32) Instr {
		return Instr{Ops: lowering.Lower(&cpu65816.Instruction{Mnemonic: name, Mode: mode, Operand: offset}, func() ir.Value { id++; return ir.Value{ID: id} })}
	}
	shape := func() (*Block, *Block) {
		p, b := &Block{}, &Block{}
		p.Code = []Instr{ins("BIT", cpu65816.ABS, 0x7000), ins("BPL", 0, 0)}
		for _, dst := range []uint32{0x22, 0x24, 0x1000, 0x1002} {
			b.Code = append(b.Code, ins("LDA", cpu65816.ABS, 0x6000), ins("STA", cpu65816.ABSX, dst))
		}
		for k := 0; k < 4; k++ {
			b.Code = append(b.Code, ins("INX", 0, 0))
		}
		b.Code = append(b.Code, ins("DEY", 0, 0), ins("BNE", 0, 0))
		return p, b
	}
	p, b := shape()
	if v, ok := rasterShape(p, b); !ok || v != (rasterLoop{0x7000, 0x6000, 0x22, 0x1000}) {
		t.Fatalf("missed stream %+v", v)
	}
	for i, mutate := range []func(*Block, *Block){
		func(p, b *Block) { p.Code[1] = ins("BMI", 0, 0) },
		func(p, b *Block) { b.Code[13] = ins("BEQ", 0, 0) },
		func(p, b *Block) { b.Code[8] = ins("DEX", 0, 0) },
		func(p, b *Block) { b.Code[6] = ins("LDA", cpu65816.ABS, 0x6010) },
		func(p, b *Block) { b.Code[7] = ins("STA", cpu65816.ABSY, 0x1002) },
		func(p, b *Block) { b.Code[7] = ins("STA", cpu65816.ABSX, 0x1004) },
		func(p, b *Block) { b.Code[2].Ops = append(b.Code[2].Ops, ir.Call{}) },
		func(p, b *Block) { b.Code[0].M = 1 },
		func(p, b *Block) { p.Yields = true },
		func(p, b *Block) { b.Barrier = "hook" },
	} {
		p, b = shape()
		mutate(p, b)
		if _, ok := rasterShape(p, b); ok {
			t.Errorf("accepted changed stream %d", i)
		}
	}
}
