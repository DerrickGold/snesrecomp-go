package decoder

import (
	"slices"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestRelocatedProgramBankTable(t *testing.T) {
	data := make(rom.Image, 0x10000)
	// The table, its two destinations and a branch are relative to the
	// execution bank, not to the original LoROM location at 01:8000.
	copy(data[0x8000:], []byte{
		0x7c, 0x03, 0x32, 0x07, 0x32, 0x0b, 0x32, // JMP ($3203,X)
		0x80, 0x02, 0xea, 0xea, 0x6b, // BRA $320b, RTL
	})
	code, err := rom.NewCodeMap(data, false, []rom.Relocation{{Source: 0x018000, Destination: 0x7e3200, Length: 12}})
	if err != nil {
		t.Fatal(err)
	}
	for _, authored := range []bool{true, false} {
		options := Options{Code: code}
		if authored {
			options.IndirectDispatch = map[uint32]DispatchAuth{0x7e3200: {Count: 2, IndexReg: "X"}}
		}
		g, err := DecodeFunction(data, 0x7e, 0x3200, 1, 0, options)
		if err != nil {
			t.Fatal(err)
		}
		if len(g.Instructions) != 3 {
			t.Fatalf("authored %v: %+v", authored, g.Order)
		}
		dispatch := g.Instructions[g.Entry].Instruction
		if !slices.Equal(dispatch.DispatchEntries, []uint32{0x7e3207, 0x7e320b}) || dispatch.DispatchOpen == authored {
			t.Fatalf("authored %v: %+v", authored, dispatch)
		}
		branch := g.Instructions[DecodeKey{PC: 0x7e3207, M: 1}]
		if branch == nil || len(branch.Successors) != 1 || branch.Successors[0].PC != 0x7e320b {
			t.Fatal("branch lost execution bank")
		}
	}
	if g, err := DecodeFunction(data, 0x7e, 0x3200, 1, 0, Options{}); err != nil || len(g.Order) != 0 {
		t.Fatal("copy leaked across decodes")
	}
}

func TestShortCodeCopy(t *testing.T) {
	image := make(rom.Image, 0x8000)
	copy(image, []byte{0xa9, 1, 2, 0x60})
	code, err := rom.NewCodeMap(image, false, []rom.Relocation{{Source: 0x008000, Destination: 0x000200, Length: 2}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeFunction(image, 0, 0x0200, 0, 0, Options{Code: code}); err == nil || !strings.Contains(err.Error(), "crosses mapped code boundary") {
		t.Errorf("partial 16-bit immediate accepted: %v", err)
	}
}

// The jump in the wrong-width decode targets table bytes. Without the
// declaration the first table instruction straddles the copy boundary.
func TestDeclaredDataStopsSpeculativeDecode(t *testing.T) {
	image := bank0(map[uint16][]byte{
		0x8000: {0x4c, 0x05, 0x02, 0xea, 0xea, 0xff, 0xff},
	})
	code, err := rom.NewCodeMap(image, false, []rom.Relocation{{Source: 0x008000, Destination: 0x000200, Length: 7}})
	if err != nil {
		t.Fatal(err)
	}
	options := Options{Code: code, DataRegions: []DataRegion{{Bank: 0, Start: 0x205, End: 0x207}}}
	for _, start := range []uint16{0x200, 0x204} {
		graph, err := DecodeFunction(image, 0, start, 0, 0, options)
		if err != nil {
			t.Fatal(err)
		}
		if len(graph.Instructions) != 1 || len(graph.Instructions[graph.Entry].Successors) != 1 || graph.Instructions[graph.Entry].Successors[0].PC != 0x205 {
			t.Fatalf("lost guarded edge from %04x: %v", start, graph.Order)
		}
	}
	// An explicit root still gets a real decode, including its bounds check.
	for _, start := range []uint16{0x205, 0x200} {
		if start == 0x200 {
			options.DataRegions = nil
		}
		if _, err := DecodeFunction(image, 0, start, 0, 0, options); err == nil || !strings.Contains(err.Error(), "crosses mapped code boundary") {
			t.Errorf("partial instruction accepted from %04x: %v", start, err)
		}
	}
}
