package regen

import (
	"path/filepath"
	"strings"
	"testing"
)

// The leaf reads a four-byte record. Its caller consumes another field,
// then walks forward. A short final span must fall back before wrapping.
func TestPromotedRecordLoop(t *testing.T) {
	code := map[uint32][]byte{
		0x8000: {0x18, 0xfb, 0xc2, 0x30, 0xa2, 0xff, 0x1f, 0x9a, 0x20, 0, 0x81, 0x80, 0xfb},
		0x8140: {0xb9, 1, 0x90, 0x85, 0x10, 0xb9, 2, 0x90, 0x85, 0x12, 0xb9, 3, 0x90, 0x85, 0x14, 0x60},
	}
	for i := 0; i < 80; i++ {
		code[0x9000] = append(code[0x9000], byte(13*i))
	}
	const cfg = "func Reset 8000 entry_mx:1,1\nfunc Loop 8100 entry_mx:0,0\nfunc Load 8140 entry_mx:0,0\n"
	input := func(body ...byte) {
		loop := []byte{0xa2, 12, 0, 0xa0, 0, 0, 0x20, 0x40, 0x81, 0xb9, 2, 0x90, 0x85, 0x16}
		loop = append(loop, body...)
		code[0x8100] = append(loop, 0xca, 0xd0, byte(6-len(loop)-3), 0x60)
	}
	for name, body := range map[string][]byte{
		"wrong stride":          {0xc8},
		"bank change":           {0x8b, 0xab, 0xc8, 0xc8, 0xc8, 0xc8},
		"possible device write": {0x8d, 0x00, 0x21, 0xc8, 0xc8, 0xc8, 0xc8},
		"diverging strides":     {0xf0, 1, 0xc8, 0xc8, 0xc8, 0xc8},
	} {
		input(body...)
		_, dir := promotedFixture(t, code, cfg, "promote-loop-records")
		if strings.Contains(generated(t, dir), "saved = window") {
			t.Error(name)
		}
	}
	input(0xc8, 0xc8, 0xc8, 0xc8)
	options := promotedOptions(t, code, cfg)
	checkedOutput(&options, "packed")
	options.Optimization.Level = "O2"
	promotedRun(t, options)
	out := generated(t, options.OutputDir)
	for _, s := range []string{"SR_PROMOTED_UNLIKELY(!resident", "saved = window", "remaining = 7u", "saved += 4", "window, 32u)", "y + 36897u <= 0x10000u"} {
		if !strings.Contains(out, s) {
			t.Fatalf("missing %q", s)
		}
	}
	build := filepath.Join(t.TempDir(), "build")
	buildPromotedCheck(t, build, options)
	sums, log := runPromotedCheck(t, build, options, 100)
	if sums["failed"] != 0 || sums["equal"] == 0 {
		t.Fatalf("%v %.500s", sums, log)
	}
}
