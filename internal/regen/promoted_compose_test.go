package regen

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// composedProgram is a routine with work of its own around two calls of
// another, which a port replaces. The replacement calls back into Nested.
var composedProgram = map[uint32][]byte{
	// CLC, XCE, REP #$30, LDX #$1FFF, TXS, JSR $8040, BRA to the JSR
	0x8000: {0x18, 0xfb, 0xc2, 0x30, 0xa2, 0xff, 0x1f, 0x9a, 0x20, 0x40, 0x80, 0x80, 0xfb},
	0x8040: {0x20, 0x00, 0x81, 0x60},
	// LDA $10, CLC, ADC #$0111, TAX, LDY $12, JSR $8140, STX $14, STY $16,
	// ADC $14, STA $0218, JSR $8140, PHP, LDA $021A, INA, STA $021A, PLP,
	// BCC +2, INC $1C, RTS
	0x8100: {0xa5, 0x10, 0x18, 0x69, 0x11, 0x01, 0xaa, 0xa4, 0x12, 0x20, 0x40, 0x81, 0x86, 0x14, 0x84, 0x16,
		0x65, 0x14, 0x8d, 0x18, 0x02, 0x20, 0x40, 0x81, 0x08, 0xad, 0x1a, 0x02, 0x1a, 0x8d, 0x1a, 0x02, 0x28,
		0x90, 0x02, 0xe6, 0x1c, 0x60},
	0x8140: {0xe6, 0x1e, 0xa6, 0x1e, 0x8a, 0x60}, // INC $1E, LDX $1E, TXA, RTS
	// LDA $20, ASL, STA $22, JSR $81A0, INX, RTS
	0x8180: {0xa5, 0x20, 0x0a, 0x85, 0x22, 0x20, 0xa0, 0x81, 0xe8, 0x60},
	// SEP #$20, LDA $22, STA $2140, REP #$20, TYA, RTS
	0x81a0: {0xe2, 0x20, 0xa5, 0x22, 0x8d, 0x40, 0x21, 0xc2, 0x20, 0x98, 0x60},
}

// TestPromotedCodeAroundReplacements compares the two bodies of every routine
// while a port replaces one in the middle. The caller keeps its registers in C
// locals, so the replacement and the guest code below it must find them all in
// CpuState, and the caller has to take back whatever they leave there.
func TestPromotedCodeAroundReplacements(t *testing.T) {
	host, err := filepath.Abs(filepath.Join("..", "..", "runtime", "tests", "promoted", "compose.c"))
	if err != nil {
		t.Fatal(err)
	}
	for _, hook := range []struct {
		name, line string
		// The routine whose fast body has to get to its end, or not at all.
		fast, replaced string
		// Blocks that one case gets through. A replacement of 8140 calls 8180.
		path string
	}{
		{"replaced", "hle_func 8140 HostB", "008100", "008140", "008100/1 008180/1 0081A0"},
		{"replaced at times", "hle_func_if 8140 HostB CheckB", "008100", "", "008100/1 008180/1 0081A0"},
		{"caller replaced at times", "hle_func_if 8100 HostA CheckA", "008100", "", "008100/1 008140/1 008109"},
	} {
		for _, output := range []string{"ordinary", "packed"} {
			t.Run(hook.name+", "+output, func(t *testing.T) {
				options := promotedOptions(t, composedProgram, "func Reset 8000 entry_mx:1,1\nfunc Main 8040 entry_mx:0,0\nfunc Caller 8100 entry_mx:0,0\n"+
					"func Child 8140 entry_mx:0,0\nfunc Nested 8180 entry_mx:0,0\nfunc Deep 81A0 entry_mx:0,0\n"+hook.line+"\n")
				checkedOutput(&options, output)
				options.HostSources = []string{host}
				found := promotedRun(t, options)
				build, report, coverage := filepath.Join(t.TempDir(), "build"), filepath.Join(t.TempDir(), "report.csv"), filepath.Join(t.TempDir(), "blocks.csv")
				buildPromotedCheck(t, build, options, "-DEXTRA_SOURCES="+host)
				t.Setenv("PROMOTED_CHECK_REPORT", report)
				t.Setenv("PROMOTED_CHECK_COVERAGE", coverage)
				paths, ways := filepath.Join(t.TempDir(), "paths.txt"), filepath.Join(t.TempDir(), "paths.csv")
				if err := os.WriteFile(paths, []byte("through "+hook.path+"\nwidth 008100/8 008180\nnowhere 008100/1 00FFFF\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PROMOTED_CHECK_PATHS", paths)
				t.Setenv("PROMOTED_CHECK_PATHS_REPORT", ways)
				sums, out := runPromotedCheck(t, build, options, 600)
				if sums["failed"] != 0 {
					t.Fatalf("%v\n%s", sums, out)
				}
				variants, blocks := readCounts(t, report), readCounts(t, coverage)
				if v := variants[hook.fast+",0,0"]; found[hook.fast+" M0X0"] != "" || v["whole"] < 50 || v["callbacks"] == 0 {
					t.Errorf("the caller does not stay fast around it: %v, %v", found[hook.fast+" M0X0"], v)
				}
				if v := variants["008180,0,0"]; v["whole"] < 50 {
					t.Errorf("the nested routine is not fast: %v", v)
				}
				if data, err := os.ReadFile(ways); err != nil || !regexp.MustCompile(`^path,blocks,equal_cases\nthrough,3,[1-9][0-9]+\nwidth,2,0\nnowhere,2,0\n$`).Match(data) {
					t.Errorf("paths: %v %s", err, data)
				}
				if hook.replaced != "" && found[hook.replaced+" M0X0"] != "replaced" {
					t.Errorf("a replaced routine has a fast body: %v", found)
				}
				back := 0
				for _, b := range blocks {
					back += b["back_machine"]
				}
				if back == 0 {
					t.Errorf("a replacement moved DB and D, and no caller gave way: %v", blocks)
				}
				t.Logf("%v", sums)
			})
		}
	}
}
