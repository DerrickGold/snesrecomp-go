package emitter

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestBeamPollEmission(t *testing.T) {
	for _, tc := range []struct {
		name string
		code []byte
		m    uint8
		want bool
	}{
		{"status bit", []byte{0x2c, 0x12, 0x42, 0x50, 0xfb}, 1, true},
		{"absolute load", []byte{0xad, 0x12, 0x42, 0x10, 0xfb}, 1, true},
		{"masked load", []byte{0xad, 0x12, 0x42, 0x29, 1, 0xd0, 0xf9}, 1, true},
		{"wide read", []byte{0x2c, 0x12, 0x42, 0xf0, 0xfb}, 0, false},
		{"different register", []byte{0x2c, 0x11, 0x42, 0xf0, 0xfb}, 1, false},
		{"forward branch", []byte{0x2c, 0x12, 0x42, 0xf0, 1, 0xea}, 1, false},
		{"poll mutates x", []byte{0xe8, 0x2c, 0x12, 0x42, 0xf0, 0xfa}, 1, false},
	} {
		for _, packed := range []bool{false, true} {
			ctx := codegen.NewContext()
			ctx.Compact = codegen.NewCompactCatalog()
			if packed {
				ctx.Compact = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{0x009000: {}})
				ctx.Compact.PackedFlow = true
			}
			ctx.Compact.Semantic.BeamPolls = true
			ctx.Compact.Semantic.Fusion = true
			image := make(rom.Image, 0x8000)
			copy(image, tc.code)
			image[len(tc.code)] = 0x60
			opt := FunctionOptions{Codegen: ctx, Name: "Status", StripEntryNames: true, OutlineFunctionEntry: true}
			r, err := EmitFunction(image, 0, 0x8000, tc.m, 1, opt)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(r.Source, "cpu_poll_beam(") != tc.want ||
				tc.want && !strings.Contains(r.Source, ") { cpu_poll_beam(cpu); ") ||
				tc.name == "absolute load" && !strings.Contains(r.Source, "cpu_poll_beam(cpu); cpu_poll_wait(") {
				t.Fatalf("%s packed=%t\n%s", tc.name, packed, r.Source)
			}
		}
	}
}
