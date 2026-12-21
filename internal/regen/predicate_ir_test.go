package regen

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

func TestPromotedPredicateOptIn(t *testing.T) {
	const cfg = "func Reset 8000 entry_mx:1,1\nfunc Poll 8100 entry_mx:1,1\n"
	for _, bank := range []byte{0x80, 0x7e} {
		for _, enable := range []bool{false, true} {
			// LDA.l bank:4212 / AND #$C0 / EOR #$80 / BNE to the exact header.
			code := map[uint32][]byte{0x8000: {0x18, 0xfb, 0x20, 0, 0x81, 0x80, 0xfb}, 0x8100: {0xaf, 0x12, 0x42, bank, 0x29, 0xc0, 0x49, 0x80, 0xd0, 0xf6, 0x60}}
			o := promotedOptions(t, code, cfg)
			o.CompactCode = true
			o.Optimization = optimization.Request{Profile: "shipping", Level: "O2"}
			if enable {
				o.Optimization.Overrides = []string{"predicate-ir"}
			}
			promotedRun(t, o)
			c := generated(t, o.OutputDir)
			if strings.Contains(c, "sr_promoted_poll_beam(") != (enable && bank == 0x80) {
				t.Fatalf("bank %02x enabled %t", bank, enable)
			}
		}
	}
}
