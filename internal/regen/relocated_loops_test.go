package regen

import (
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestRelocatedLoopPCs(t *testing.T) {
	data := make(rom.Image, 65536)
	data[0x7fd5], data[0x7fde], data[0x7fdf] = 0x20, 0xff, 0xff
	code, err := rom.NewCodeMap(data, false, []rom.Relocation{{Source: 0x008000, Destination: 0x7e3100, Length: 16}})
	if err != nil {
		t.Fatal(err)
	}
	key := func(pc uint32) decoder.DecodeKey { return decoder.DecodeKey{PC: pc} }
	a, b, c, d, e, out := key(0x7e3100), key(0x7e3102), key(0x7e3105), key(0x7e3107), key(0x7e3109), key(0x7e3110)
	other := a
	other.M = 1
	g := decoder.Graph{Code: code, Order: []decoder.DecodeKey{a, b, c, d, e, out, other}, Instructions: map[decoder.DecodeKey]*decoder.DecodedInstruction{}}
	for k, next := range map[decoder.DecodeKey][]decoder.DecodeKey{
		a: {b}, b: {c}, c: {b, other, d}, d: {e}, e: {e, out}, out: {out, d}, other: {},
	} {
		g.Instructions[k] = &decoder.DecodedInstruction{Key: k, Successors: next}
	}
	got := relocatedLoopPCs(&g)
	slices.Sort(got)
	if !slices.Equal(got, []uint32{b.PC, c.PC, e.PC}) {
		t.Fatalf("relocated cycles %x", got)
	}
}
