package decoder

import (
	"encoding/binary"
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func thresholdFixture() rom.Image {
	image := make(rom.Image, 0x8000)
	copy(image, []byte{0xa2, 0x00, 0x84, 0x7c, 0, 0}) // LDX #script / JMP (0,X)
	copy(image[0x100:], []byte{
		0x86, 0x32, 0xbd, 2, 0, 0x85, 0x34, // save X and the pointer from script+2
		0xa0, 0, 0, 0xa5, 0x48, // LDY #0 / LDA sample
		0xd1, 0x34, 0xc8, 0xc8, 0x90, 0xfa, // CMP (dp),Y / INY / INY / BCC back
		0x98, 0x65, 0x32, 0xa8, 0xbe, 1, 0, 0x7c, 0, 0, // Y + X + carry + displacement
	})
	// The fourth record is valid code but beyond the zero sentinel.
	copy(image[0x400:], []byte{0, 0x81, 0, 0x85, 0, 0x86, 0x10, 0x86, 0x20, 0x86, 0x30, 0x86})
	copy(image[0x500:], []byte{0x90, 0, 0x40, 0, 0, 0, 0x80, 0})
	for i := range 4 {
		binary.LittleEndian.PutUint16(image[0x600+16*i:], uint16(0x8700+16*i))
		image[0x700+16*i] = 0x60 // RTS
	}
	return image
}

func thresholdGraph(t *testing.T, image rom.Image, pc uint16, m, x uint8) *Graph {
	t.Helper()
	g, err := DecodeFunction(image, 0, pc, m, x, Options{MaxInstructions: 64})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestIndexedWalkThresholdRecords(t *testing.T) {
	image := thresholdFixture()
	handler := thresholdGraph(t, image, 0x8100, 0, 0)
	graphs := []*Graph{thresholdGraph(t, image, 0x8000, 0, 0), handler}
	cache := NewDiscoveryCache()
	for _, jobs := range []int{1, 4} {
		got, limits := IndexedDispatchWalkTargets(image, graphs, nil, &ThreadedScripts{}, jobs, cache)
		if !slices.Equal(got, []uint32{0x8100, 0x8700, 0x8710, 0x8720}) || len(limits) != 0 {
			t.Fatalf("jobs=%d got %06X, limits %v", jobs, got, limits)
		}
	}
	jump := handler.Instructions[DecodeKey{PC: 0x8119}].Instruction
	if len(handler.UnresolvedIndirects) != 1 || len(jump.DispatchEntries) != 0 {
		t.Fatal("candidate discovery closed the live jump")
	}
	links, calls := ScriptTransitions(image, graphs, nil, 1)
	for _, edges := range []map[ScriptLink]struct{}{links, calls} {
		for edge := range edges {
			if edge.Site.Address == 0x8119 {
				t.Fatalf("candidate authorized a direct link: %+v", edge)
			}
		}
	}
}

func TestThresholdRefusesAmbiguousHandlers(t *testing.T) {
	for _, width := range [][2]uint8{{1, 0}, {0, 1}, {1, 1}} {
		image := thresholdFixture()
		if width[1] == 1 {
			// LDY #0 has a one-byte operand in this width.
			copy(image[0x109:], image[0x10a:0x11c])
		}
		g := thresholdGraph(t, image, 0x8100, width[0], width[1])
		last := g.Order[len(g.Order)-1]
		if g.Instructions[last].Instruction.Opcode != 0x7c || newIndexTracer(g, nil).thresholdAt(last) != nil {
			t.Errorf("expected a rejected jump for M/X %v", width)
		}
	}
	for _, tc := range []struct {
		name   string
		offset int
		change byte
	}{
		{"opposite carry", 0x110, 0xb0},
		{"nonuniform step", 0x10f, 0x88},
		{"branch misses comparison", 0x111, 0xfc},
		{"different compare pointer", 0x10d, 0x36},
		{"overlapping scratch words", 0x101, 0x33},
		{"different saved index", 0x114, 0x38},
		{"nonzero initial index", 0x108, 1},
		{"record list overlaps pointer", 0x117, 0},
		{"pointer overlaps handler", 0x103, 1},
		{"nonzero jump displacement", 0x11a, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			image := thresholdFixture()
			image[tc.offset] = tc.change
			if tc.offset == 0x101 { // Move both STX and ADC to isolate the alias.
				image[0x114] = tc.change
			}
			g := thresholdGraph(t, image, 0x8100, 0, 0)
			if newIndexTracer(g, nil).thresholdAt(DecodeKey{PC: 0x8119}) != nil {
				t.Fatal("accepted ambiguous selector")
			}
		})
	}
}

func TestThresholdTableBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(rom.Image)
		region DataRegion
		want   []uint32
	}{
		{"shifted fields", func(b rom.Image) {
			// Insert a word between the handler address and its operands.
			copy(b[0x404:], b[0x402:0x40c])
			b[0x103], b[0x117] = 4, 3
		}, DataRegion{}, []uint32{0x8700, 0x8710, 0x8720}},
		{"odd ladder", func(b rom.Image) { copy(b[0x501:], b[0x500:0x506]); b[0x402] = 1 }, DataRegion{}, []uint32{0x8700, 0x8710, 0x8720}},
		{"same record twice", func(b rom.Image) { b[0x406] = 0 }, DataRegion{}, []uint32{0x8700, 0x8720}},
		{"declared ladder", nil, DataRegion{Start: 0x8500, End: 0x8506}, []uint32{0x8700, 0x8710, 0x8720}},
		{"split ladder", nil, DataRegion{Start: 0x8502, End: 0x8506}, nil},
		{"split record", nil, DataRegion{Start: 0x8611, End: 0x8612}, nil},
		{"data target", nil, DataRegion{Start: 0x8710, End: 0x8711}, nil},
		{"table crosses data", nil, DataRegion{Start: 0x8407, End: 0x8408}, nil},
		{"increasing", func(b rom.Image) { b[0x502] = 0x91 }, DataRegion{}, nil},
		{"equal", func(b rom.Image) { b[0x502] = 0x90 }, DataRegion{}, nil},
		{"near bank end", func(b rom.Image) { b[0x402], b[0x403], b[0x7ffe] = 0xfe, 0xff, 0x90 }, DataRegion{}, nil},
		{"truncated record", func(b rom.Image) { b[0x406], b[0x407] = 0xff, 0xff }, DataRegion{}, nil},
		{"overlapping words", func(b rom.Image) { b[0x406], b[0x602], b[0x887] = 1, 0x88, 0x60 }, DataRegion{}, nil},
		{"code as ladder", func(b rom.Image) { b[0x402], b[0x403] = 8, 0x81 }, DataRegion{}, nil},
		{"code as record", func(b rom.Image) { b[0x406], b[0x407], b[0x3d32] = 1, 0x81, 0x60 }, DataRegion{}, nil},
		{"ladder as record", func(b rom.Image) {
			// The word at $8502 is both a threshold and a plausible
			// handler address. Following it would invent a new target.
			b[0x406], b[0x407] = 2, 0x85
			b[0x501], b[0x503], b[0x740] = 0x99, 0x87, 0x60
		}, DataRegion{}, nil},
		{"handler points into script", func(b rom.Image) {
			// A pointer to $8660 makes byte $8404 look like RTS.
			b[0x404], b[0x660], b[0x661] = 0x60, 0, 0x87
			b[0x610], b[0x611] = 4, 0x84
		}, DataRegion{}, nil},
		{"invalid last handler", func(b rom.Image) { b[0x720] = 0 }, DataRegion{}, nil},
		{"trap in middle", func(b rom.Image) { b[0x710] = 0xdb }, DataRegion{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			image := thresholdFixture()
			if tc.change != nil {
				tc.change(image)
			}
			got, _ := IndexedDispatchWalkTargets(image, []*Graph{thresholdGraph(t, image, 0x8000, 0, 0)}, []DataRegion{tc.region}, &ThreadedScripts{}, 1, nil)
			want := append([]uint32{0x8100}, tc.want...)
			if !slices.Equal(got, want) {
				t.Fatalf("got %06X, want %06X", got, want)
			}
		})
	}
}

func TestThresholdRejectsAmbiguousDefinition(t *testing.T) {
	image := thresholdFixture()
	graph := thresholdGraph(t, image, 0x8100, 0, 0)
	// An additional incoming path can reach the jump without executing
	// LDX. A matching sequence in memory alone must not be sufficient.
	jump := DecodeKey{PC: 0x8119}
	other := graph.Instructions[DecodeKey{PC: 0x810a}]
	other.Successors = append(other.Successors, jump)
	if newIndexTracer(graph, nil).thresholdAt(jump) != nil {
		t.Fatal("accepted two reaching definitions of X")
	}
}

func TestThresholdLadderLimit(t *testing.T) {
	// Every record, even the first one beyond the limit, is valid.
	image := thresholdFixture()
	for i := 0; i <= scriptWalkListLimit; i++ {
		binary.LittleEndian.PutUint16(image[0x500+2*i:], uint16(scriptWalkListLimit-i))
		binary.LittleEndian.PutUint16(image[0x404+2*i:], 0x8600)
	}
	for _, valid := range []bool{false, true} {
		if valid {
			image[0x500+2*(scriptWalkListLimit-1)] = 0
		}
		got, _ := IndexedDispatchWalkTargets(image, []*Graph{thresholdGraph(t, image, 0x8000, 0, 0)}, nil, &ThreadedScripts{}, 1, nil)
		if slices.Contains(got, uint32(0x8700)) != valid {
			t.Fatalf("valid=%v got %06X", valid, got)
		}
	}
}

func TestThresholdKeepsOrdinaryIndexTrace(t *testing.T) {
	image := thresholdFixture()
	// A similar loop, but an immediate ADC and no proof of the comparison
	// pointer. The ordinary trace still sees the table with a constant base.
	copy(image, []byte{0xa0, 0, 0, 0xa5, 0x48, 0xd1, 0x34, 0xc8, 0xc8, 0x90, 0xfa, 0x98, 0x69, 0, 0x84, 0xa8, 0xbe, 0, 0, 0x7c, 0, 0})
	copy(image[0x400:], []byte{0, 0x86, 0, 0})
	got, _ := IndexedDispatchWalkTargets(image, []*Graph{thresholdGraph(t, image, 0x8000, 0, 0)}, nil, &ThreadedScripts{}, 1, nil)
	if !slices.Contains(got, uint32(0x8700)) {
		t.Fatalf("lost ordinary target, got %06X", got)
	}
}

// Two incoming script positions use one handler. The table belongs to the
// position, so caching by handler alone must not hide the second record.
func TestThresholdSharedHandler(t *testing.T) {
	image := thresholdFixture()
	copy(image[0x40:], []byte{0xa2, 0x40, 0x84, 0x7c, 0, 0})
	copy(image[0x440:], []byte{0, 0x81, 4, 0x85, 0x30, 0x86})
	graphs := []*Graph{thresholdGraph(t, image, 0x8000, 0, 0), thresholdGraph(t, image, 0x8040, 0, 0)}
	got, _ := IndexedDispatchWalkTargets(image, graphs, nil, &ThreadedScripts{}, 4, nil)
	if !slices.Equal(got, []uint32{0x8100, 0x8700, 0x8710, 0x8720, 0x8730}) {
		t.Fatalf("got %06X", got)
	}
}
