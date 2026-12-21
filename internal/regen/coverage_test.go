package regen

import (
	"reflect"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestCoveragePhysicalUnion(t *testing.T) {
	image := make(rom.Image, 0x8000)
	code, err := rom.NewCodeMap(image, false, []rom.Relocation{{Source: 0x008010, Destination: 0x7e1000, Length: 8}})
	if err != nil {
		t.Fatal(err)
	}
	repo := repository{image: image, code: code, allDataRegions: []decoder.DataRegion{{Bank: 0, Start: 0x8002, End: 0x8005}}}
	g := &decoder.Graph{Instructions: map[decoder.DecodeKey]*decoder.DecodedInstruction{}}
	add := func(pc uint32, m, n uint8) {
		k := decoder.DecodeKey{PC: pc, M: m}
		g.Instructions[k] = &decoder.DecodedInstruction{Key: k, Instruction: &cpu65816.Instruction{Length: n}}
	}
	add(0x8000, 1, 2)
	add(0x8000, 0, 3)
	add(0x808000, 1, 2)
	add(0x7e1000, 0, 2)
	add(0xffff, 0, 2)
	c := repo.coverage([]*decoder.Graph{g, g})
	want := []CoverageRange{{0, 2, "decoded"}, {2, 3, "overlap"}, {3, 5, "data"}, {5, 16, "unclassified"}, {16, 18, "decoded"}, {18, 32767, "unclassified"}, {32767, 32768, "decoded"}}
	if !reflect.DeepEqual(c.Ranges, want) || c.Unmapped != 1 {
		t.Fatalf("bad union: %+v", c)
	}
}
