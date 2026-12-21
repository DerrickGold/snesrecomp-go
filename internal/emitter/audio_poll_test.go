package emitter

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestAccumulatorPortPoll(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		m, bank, port, branch, rel byte
		want                       string
	}{
		{"byte until change", 1, 0, 0x43, 0xf0, 0xfa, "0x2143u, 1u, true"},
		{"byte until equal", 1, 0, 0x40, 0xd0, 0xfa, "0x2140u, 1u, false"},
		{"word until equal", 0, 0x80, 0x42, 0xd0, 0xfa, "0x2142u, 2u, false"},
		{"word wraps", 0, 0, 0x43, 0xd0, 0xfa, ""},
		{"WRAM", 1, 0x7e, 0x40, 0xd0, 0xfa, ""},
		{"ROM", 1, 0xc0, 0x40, 0xd0, 0xfa, ""},
		{"outside ports", 1, 0, 0x44, 0xd0, 0xfa, ""},
		{"carry branch", 1, 0, 0x40, 0xb0, 0xfa, ""},
		{"not a loop", 1, 0, 0x40, 0xd0, 0, ""},
	} {
		for _, mode := range []string{"ordinary", "compact", "packed"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				ctx := codegen.NewContext()
				if mode == "packed" {
					ctx.Compact = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{})
					ctx.Compact.PackedFlow = true
				} else if mode == "compact" {
					ctx.Compact = codegen.NewCompactCatalog()
				}
				image := make(rom.Image, 0x8000)
				copy(image, []byte{0xcf, tc.port, 0x21, tc.bank, tc.branch, tc.rel, 0x6b})
				result, err := EmitFunction(image, 0, 0x8000, tc.m, 1, FunctionOptions{Name: "Poll", Codegen: ctx, StripEntryNames: true, OutlineFunctionEntry: true})
				if err != nil {
					t.Fatal(err)
				}
				const call = "cpu_poll_apu_port_a("
				if tc.want == "" {
					if strings.Contains(result.Source, call) {
						t.Fatal(result.Source)
					}
				} else if !strings.Contains(result.Source, " && !"+call+"cpu, 0x008000u, "+tc.want+")") {
					t.Fatal(result.Source)
				}
			})
		}
	}
}
