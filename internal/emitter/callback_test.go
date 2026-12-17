package emitter

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/config"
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

func TestCallbackHookScope(t *testing.T) {
	// The loop calls through (abs,X). Its only ordinary exit is a real
	// host dispatcher, which must stay live outside the accelerated loop.
	image := make(rom.Image, 0x8000)
	copy(image, []byte{0xca, 0xf0, 0x07, 0x86, 0x20, 0xfc, 0, 1, 0x80, 0xf6, 0x6c, 0, 0x40})
	for _, packed := range []bool{false, true} {
		for _, tc := range []struct {
			name        string
			hook        uint16
			owner, want bool
		}{
			{"exit only", 0, false, true},
			{"loop head", 0x8000, false, false},
			{"call prefix", 0x8003, false, false},
			{"indexed call", 0x8005, false, false},
			{"loop latch", 0x8008, false, false},
			{"conditional owner", 0, true, false},
		} {
			ctx := codegen.NewContext()
			ctx.Compact = codegen.NewCompactCatalog()
			if packed {
				ctx.Compact = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{0x009000: {}})
				ctx.Compact.PackedFlow = true
			}
			var err error
			ctx.Compact.Semantic, err = codegen.ParseSemanticOptions("callbacks,chains,entries")
			if err != nil {
				t.Fatal(err)
			}
			opt := FunctionOptions{Codegen: ctx, Name: "Iteration", StripEntryNames: true, OutlineFunctionEntry: true, UnresolvedAllowed: true}
			opt.HLEDispatch = map[uint16]string{0x800a: "HandleExit"}
			if tc.hook != 0 {
				opt.HLEDispatch[tc.hook] = "Observe"
			}
			opt.Decode.HLEDispatch = opt.HLEDispatch
			if tc.owner {
				opt.HLEFunctionIf = config.HLEFunctionIf{Predicate: "Admit", Function: "Replace"}
			}
			r, err := EmitFunction(image, 0, 0x8000, 0, 0, opt)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(r.Source, "int _cb = sr_compact_callback_") != tc.want ||
				!strings.Contains(r.Source, "HandleExit(cpu)") ||
				!strings.Contains(r.Source, "case 3: goto L_8008_M1X1;") ||
				tc.owner && !strings.Contains(r.Source, "Admit(cpu)") ||
				r.LeafEffects != nil || r.NestedFlow != nil {
				t.Fatalf("%s packed=%t lost callback isolation or exit\n%s", tc.name, packed, r.Source)
			}
		}
	}
}
