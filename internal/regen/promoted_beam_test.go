package regen

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

func TestPromotedBeamPoll(t *testing.T) {
	for _, tc := range []struct {
		name string
		code []byte
		bank string
	}{
		{"busy", []byte{0xad, 0x12, 0x42, 0x4a, 0xb0, 0xfa, 0x60}, "db"},
		{"explicit bank", []byte{0xaf, 0x12, 0x42, 0x80, 0x4a, 0x90, 0xf9, 0x60}, "0x80u"},
		{"wrong bank", []byte{0xaf, 0x12, 0x42, 0x7e, 0x4a, 0x90, 0xf9, 0x60}, ""},
		{"rotate uses carry", []byte{0xad, 0x12, 0x42, 0x6a, 0xb0, 0xfa, 0x60}, ""},
		{"not self", []byte{0xad, 0x12, 0x42, 0x4a, 0xb0, 0, 0x60}, ""},
		{"other port", []byte{0xad, 0x11, 0x42, 0x4a, 0xb0, 0xfa, 0x60}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code := map[uint32][]byte{0x8000: {0x18, 0xfb, 0x20, 0, 0x81, 0x80, 0xfb}, 0x8100: tc.code}
			const cfg = "func Reset 8000 entry_mx:1,1\nfunc Poll 8100 entry_mx:1,1\n"
			for _, off := range []bool{false, true} {
				o := promotedOptions(t, code, cfg)
				o.CompactCode = true
				o.Optimization = optimization.Request{Profile: "shipping", Level: "O2"}
				if off {
					o.Optimization.Overrides = []string{"no-beam-polls"}
				}
				promotedRun(t, o)
				c := generated(t, o.OutputDir)
				want := tc.bank != "" && !off
				if strings.Contains(c, "sr_promoted_poll_beam(") != want || want && !strings.Contains(c, "sr_promoted_poll_beam("+tc.bank+");") {
					t.Fatalf("off=%t want %q", off, tc.bank)
				}
			}
		})
	}
}
