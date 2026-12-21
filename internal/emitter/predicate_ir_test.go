package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
	"strings"
	"testing"
)

func TestPredicateAndSearchEmission(t *testing.T) {
	for _, fusion := range []bool{false, true} {
		for _, enabled := range []bool{false, true} {
			ctx := codegen.NewContext()
			c := codegen.NewCompactCatalog()
			ctx.Compact = c
			c.Semantic.BeamPolls = true
			c.Semantic.Fusion = fusion
			c.Semantic.SearchLogic = enabled
			c.Semantic.PredicateIR = enabled
			image := make(rom.Image, 0x8000)
			// Mask and invert a status bit, then execute a separate logic chain.
			copy(image, []byte{0xad, 0x12, 0x42, 0x29, 0xc0, 0x49, 0x80, 0xd0, 0xf7, 0x29, 0x33, 0x09, 0x55, 0x49, 0x99, 0x60})
			r, err := EmitFunction(image, 0, 0x8000, 1, 1, FunctionOptions{Codegen: ctx, Name: "Status", StripEntryNames: true, OutlineFunctionEntry: true})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(r.Source, "cpu_poll_beam(") != enabled || (c.SemanticCounts()["SEARCH_LOGIC"] > 0) != enabled {
				t.Fatalf("enabled %t fusion %t counts %+v", enabled, fusion, c.SemanticCounts())
			}
		}
	}
}
