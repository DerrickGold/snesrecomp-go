package regen

import (
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
	"testing"
)

func TestIndexedDestinationEvidence(t *testing.T) {
	image := make(rom.Image, 0x8000)
	copy(image[0x1000:], []byte{0x00, 0x91, 0, 0, 0x40, 0x91, 0x80, 0x91})
	copy(image[0x1100:], []byte{0xea, 0x60})
	image[0x1140] = 0x60
	image[0x1180] = 0x60
	repo := repository{image: image, allDataRegions: []decoder.DataRegion{{Bank: 0, Start: 0x9180, End: 0x9181}}}
	input := func(name string, mode cpu65816.AddressingMode, operand uint32) *decoder.DecodedInstruction {
		return &decoder.DecodedInstruction{Instruction: &cpu65816.Instruction{Mnemonic: name, Mode: mode, Operand: operand}}
	}
	body := []*decoder.DecodedInstruction{input("AND", cpu65816.IMM, 3), input("ASL", cpu65816.ACC, 0), input("TAX", 0, 0)}
	examine := func(table uint32, ops []*decoder.DecodedInstruction) IndexedJump {
		j := IndexedJump{Table: table, Open: true}
		repo.inspectIndexedJump(&j, ops, []uint32{0x9100}, map[ir.HandlerKey]bool{{Address: 0x9100}: true})
		return j
	}
	j := examine(0x9000, body)
	if j.Stride != 2 || j.Max != 6 || len(j.Slots) != 4 || !j.Slots[0].Decoded || !j.Slots[0].Listed || len(j.Slots[0].Prefix) != 2 || j.Slots[1].Stop != "unmapped" || j.Slots[2].Target != 0x9140 || j.Slots[2].Listed || j.Slots[3].Stop != "data" {
		t.Fatalf("%+v", j)
	}
	if examine(0x1000, body).Stop != "dynamic-source" || examine(0xffff, body).Stop != "bank-end" || examine(0x9000, nil).Stop != "unknown-stride" {
		t.Fatal("unbounded table walk")
	}
	k := examine(0x9000, []*decoder.DecodedInstruction{input("LDX", cpu65816.IMM, 4)})
	if k.Stride != 0 || len(k.Slots) != 1 || k.Slots[0].Source != 0x9004 {
		t.Fatal(k)
	}
}
