package regen

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The index is chosen at run time. Exercise the repeated open target, two
// indices for the same closed target, and a different open target which
// must retain ordinary dispatch. Both open bodies inspect the stacked PC.
func TestPromotedMixedCallTable(t *testing.T) {
	program := map[uint32][]byte{
		// Enter native mode, set up the stack and call the driver in a loop.
		0x8000: {0x18, 0xfb, 0xc2, 0x30, 0xa2, 0xff, 0x1f, 0x9a, 0x20, 0x40, 0x80, 0x80, 0xfb},
		// LDA dp, AND #30, TAX, JSR ($8200,X), INC dp, RTS
		0x8040: {0xa5, 0x10, 0x29, 30, 0, 0xaa, 0xfc, 0, 0x82, 0xe6, 0x10, 0x60},
		0x8100: {0x68, 0x48, 0x85, 0x12, 0x60},
		0x8120: {0xe6, 0x14, 0x60},
		0x8140: {0xfa, 0xda, 0x86, 0x16, 0x60},
		0x8200: {0, 0x81, 0x20, 0x81, 0x40, 0x81, 0x20, 0x81},
	}
	for len(program[0x8200]) < 32 {
		program[0x8200] = append(program[0x8200], 0, 0x81)
	}
	options := promotedOptions(t, program, "func Reset 8000 entry_mx:1,1\nfunc Driver 8040 entry_mx:0,0\n"+
		"func Primary 8100 entry_mx:0,0\nfunc Leaf 8120 entry_mx:0,0\nfunc Other 8140 entry_mx:0,0\n"+
		"indirect_dispatch 8046 16 idx:X tables:8200 transfer:call\n")
	checkedOutput(&options, "packed")
	found := promotedRun(t, options)
	source := generated(t, options.OutputDir)
	for _, want := range []string{"_choices[] = {254,0,255,0,", "sr_promoted_call_open(", "sr_compact_dispatch_indexed(cpu, &"} {
		if !strings.Contains(source, want) {
			t.Fatalf("missing %q in mixed table output: %v", want, found)
		}
	}
	build := filepath.Join(t.TempDir(), "build")
	buildPromotedCheck(t, build, options)
	paths, report := filepath.Join(build, "paths"), filepath.Join(build, "coverage.csv")
	if err := os.WriteFile(paths, []byte("primary 008046/1 008100/1 008049/1\nleaf 008046/1 008120/1 008049/1\nother 008046/1 008140/1 008049/1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROMOTED_CHECK_PATHS", paths)
	t.Setenv("PROMOTED_CHECK_PATHS_REPORT", report)
	sums, out := runPromotedCheck(t, build, options, 256)
	if sums["failed"] != 0 || sums["equal"] == 0 {
		t.Fatal(out)
	}
	data, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, arm := range []string{"primary", "leaf", "other"} {
		if !regexp.MustCompile("(?m)^" + arm + ",3,[1-9][0-9]*$").Match(data) {
			t.Fatalf("missing %s coverage: %s", arm, data)
		}
	}
}
