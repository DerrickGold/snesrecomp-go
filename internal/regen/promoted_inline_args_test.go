package regen

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Both callees pop the actual return word and advance it
// across five bytes of data. The promoted call site must distinguish the
// word on the 65816 stack from the block to resume after the call.
func TestPromotedInlineArgs(t *testing.T) {
	program := map[uint32][]byte{
		// CLC, XCE, REP #$30, LDX #$1FFF, TXS, JSR $8040, BRA to the JSR
		0x8000: {0x18, 0xfb, 0xc2, 0x30, 0xa2, 0xff, 0x1f, 0x9a, 0x20, 0x40, 0x80, 0x80, 0xfb},
		// JSR pushes $8042 and resumes at $8048. JSL pushes $804D and
		// resumes at $8053. Each continuation stores a separate marker.
		0x8040: {
			0x20, 0x00, 0x81, 0x00, 0xff, 0x40, 0x00, 0x40, 0xe6, 0x14,
			0x22, 0x20, 0x81, 0x00, 0x00, 0xff, 0x40, 0x00, 0x40, 0xe6, 0x16,
			// The same short helper also consumes the data at $8058.
			0x20, 0x00, 0x81, 0x00, 0xbb, 0x40, 0x00, 0x40, 0xe6, 0x18, 0x60,
		},
		// REP #$20, PLA, TAX, CLC, ADC #5, PHA, LDA $0001,X, STA dp, RTS.
		// X must still name the original stacked PC when reading the arguments.
		0x8100: {0xc2, 0x20, 0x68, 0xaa, 0x18, 0x69, 5, 0, 0x48, 0xbd, 1, 0, 0x85, 0x10, 0x60},
		// PLX, STX dp, INX x5, PHX, RTL
		0x8120: {0xfa, 0x86, 0x12, 0xe8, 0xe8, 0xe8, 0xe8, 0xe8, 0xda, 0x6b},
	}
	options := promotedOptions(t, program, "func Reset 8000 entry_mx:1,1\nfunc Caller 8040 entry_mx:0,0\n"+
		"func ShortArgs 8100 entry_mx:0,0\nfunc LongArgs 8120 entry_mx:0,0\ninline_args_for 8100 5\ninline_args 804A 5\n")
	checkedOutput(&options, "packed")
	found := promotedRun(t, options)
	source := generated(t, options.OutputDir)
	if strings.Count(source, "sr_promoted_call_open(") < 3 {
		t.Fatalf("expected all calls to use open activations: %v", found)
	}

	// Require matching RAM and registers in a run that completed both
	// promoted callees and all three continuations without falling back.
	dir := t.TempDir()
	build, paths, report := filepath.Join(dir, "build"), filepath.Join(dir, "paths.txt"), filepath.Join(dir, "paths.csv")
	buildPromotedCheck(t, build, options)
	if err := os.WriteFile(paths, []byte("both 008040/1 008100/1 008048/1 008120/1 008053/1 00805D/1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROMOTED_CHECK_PATHS", paths)
	t.Setenv("PROMOTED_CHECK_PATHS_REPORT", report)
	sums, out := runPromotedCheck(t, build, options, 100)
	data, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	if sums["failed"] != 0 || !regexp.MustCompile(`(?m)^both,6,[1-9][0-9]*$`).Match(data) {
		t.Fatalf("%s\n%s", data, out)
	}
	t.Logf("%s", data)
}
