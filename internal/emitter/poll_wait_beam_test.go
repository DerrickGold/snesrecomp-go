package emitter

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// The poll may already have had dead NZ writes removed, or the second
// counter read fused with AND. Neither changes the reported condition.
func TestBeamWaitInventory(t *testing.T) {
	// SEP #$20 / LDA latch / LDA V / XBA / LDA V / XBA / CMP low RAM / BNE
	line := []byte{0xe2, 0x20, 0xad, 0x37, 0x21, 0xad, 0x3d, 0x21, 0xeb, 0xad, 0x3d, 0x21, 0xeb, 0xcd, 0x52, 0x07, 0xd0, 0xee, 0x60}
	// LDA latch / LDX H / LDA H / AND #1 / BNE / CPX #32 / BCC / CPX #55 / BCS
	window := []byte{0xad, 0x37, 0x21, 0xae, 0x3c, 0x21, 0xad, 0x3c, 0x21, 0x29, 1, 0xd0, 0xf3, 0xe0, 32, 0x90, 0xef, 0xe0, 55, 0xb0, 0xeb, 0x60}
	zero := append(append([]byte{}, line[2:13]...), 0xc9, 0, 0xd0, 0xf1, 0x60)
	for _, mode := range []string{"ordinary", "native", "packed"} {
		t.Run(mode, func(t *testing.T) {
			extract := func(program []byte) *ir.Wait {
				t.Helper()
				img := make(rom.Image, 0x8000)
				copy(img, program)
				generate := func(inventory bool) *FunctionResult {
					t.Helper()
					r, err := EmitFunction(img, 0, 0x8000, 1, 1, FunctionOptions{Name: "Beam", Codegen: waitCodegen(mode), InventoryRegions: inventory})
					if err != nil {
						t.Fatal(err)
					}
					return r
				}
				r := generate(true)
				if generate(false).Source != r.Source {
					t.Fatal("report changed generated C")
				}
				var found *ir.Wait
				for _, b := range r.RegionInventory.Blocks {
					if w := b.Wait; w != nil && w.Kind == ir.BeamCounterPoll {
						if found != nil || w.Beam == nil || w.Read == nil || w.Width != 1 || w.Beam.HeaderPC != 0x8000 {
							t.Fatalf("invalid beam report %+v at %x", w, b.PC)
						}
						found = w
					}
				}
				return found
			}
			if w := extract(line); w == nil || w.Read.Offset != 0x213d || w.Beam.Mask != 255 || w.Beam.EqualRead == nil ||
				*w.Beam.EqualRead != (ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x752}) {
				t.Fatalf("line wait %+v", w)
			}
			if w := extract(zero); w == nil || w.Beam.Equal == nil || *w.Beam.Equal != 0 {
				t.Fatalf("line zero %+v", w)
			}
			if w := extract(window); w == nil || w.Read.Offset != 0x213c || w.Beam.Mask != 511 || w.Beam.Range == nil ||
				*w.Beam.Range != (ir.BeamRange{Min: 32, Limit: 55}) {
				t.Fatalf("range wait %+v", w)
			}
			vertical := append([]byte{}, window...)
			vertical[3], vertical[13], vertical[17] = 0xac, 0xc0, 0xc0 // LDY, CPY, CPY
			vertical[4], vertical[7] = 0x3d, 0x3d
			if w := extract(vertical); w == nil || w.Read.Offset != 0x213d || w.Beam.Range == nil {
				t.Fatalf("vertical range via Y %+v", w)
			}
			for _, tt := range []struct {
				name  string
				code  []byte
				at    int
				value byte
			}{
				{"no latch", line, 3, 0x38}, {"other counter", line, 10, 0x3c}, {"write", line, 9, 0x8d},
				{"indexed target", line, 13, 0xdd}, {"device target", line, 15, 0x21}, {"no swap", line, 8, 0xea},
				{"inverted", line, 16, 0xf0}, {"other mask", window, 10, 0x81}, {"wrong side", window, 15, 0xb0},
				{"wrong register", window, 17, 0xc0}, {"empty range", window, 18, 32}, {"wrong target", window, 20, 0xee},
			} {
				bad := append([]byte{}, tt.code...)
				bad[tt.at] = tt.value
				if w := extract(bad); w != nil {
					t.Errorf("%s accepted: %+v", tt.name, w)
				}
			}
		})
	}
}
