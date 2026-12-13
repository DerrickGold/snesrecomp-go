package emitter

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestCallbackLoopEmission(t *testing.T) {
	// DEX / BEQ out / STX dp / JSR (abs,X) / BRA loop / RTS. The same
	// synthetic loop has four live-width continuations after the callback.
	image := make(rom.Image, 0x8000)
	copy(image, []byte{0xca, 0xf0, 0x07, 0x86, 0x20, 0xfc, 0, 1, 0x80, 0xf6, 0x60})
	for _, packed := range []bool{false, true} {
		for _, mode := range []string{"shared-calls", "callbacks", "callbacks,chains,entries"} {
			ctx := codegen.NewContext()
			c := codegen.NewCompactCatalog()
			if packed {
				c = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{0x009000: {}})
				c.PackedFlow = true
			}
			ctx.Compact = c
			var err error
			c.Semantic, err = codegen.ParseSemanticOptions(mode)
			if err != nil {
				t.Fatal(err)
			}
			opt := FunctionOptions{Codegen: ctx, Name: "Iteration", StripEntryNames: true, OutlineFunctionEntry: true, UnresolvedAllowed: true}
			r, err := EmitFunction(image, 0, 0x8000, 0, 0, opt)
			if err != nil {
				t.Fatal(err)
			}
			active := c.Semantic.Callbacks
			if strings.Contains(r.Source, "int _cb = sr_compact_callback_") != active ||
				strings.Contains(r.Source, "int _jsr = sr_call_indexed(") != active ||
				!strings.Contains(r.Source, "live post-call M/X") || !strings.Contains(r.Source, "case 3: goto L_8008_M1X1;") {
				t.Fatalf("unexpected callback or landing, packed=%t %s\n%s", packed, mode, r.Source)
			}
			if active {
				opt.HLEDispatch = map[uint16]string{0x8003: "observe"}
				r, err = EmitFunction(image, 0, 0x8000, 0, 0, opt)
				if err != nil || strings.Contains(r.Source, "int _cb = sr_compact_callback_") {
					t.Fatalf("swallowed an entry hook: %v", err)
				}
			}
		}
	}
}
