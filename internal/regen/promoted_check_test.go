package regen

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

// promotedProgram touches what promoted bodies treat in a way of their own:
// fields of an object, a wait that the host ends, a jump table, a port of the
// sound CPU, the bank mirror, a status round trip, a buffer filled with
// pushes, and routines that drop their caller or return where they like.
var promotedProgram = map[uint32][]byte{
	// CLC, XCE, REP #$30, LDX #$1FFF, TXS, JSR $8040, BRA to the JSR
	0x8000: {0x18, 0xfb, 0xc2, 0x30, 0xa2, 0xff, 0x1f, 0x9a, 0x20, 0x40, 0x80, 0x80, 0xfb},
	// PHP, REP #$30, LDX #$0200, JSR $8080, JSR $80A0, LDX #$0002,
	// JSR ($8060,X), JSR $8120, JSR $8140, JSR $8180, JSR $81C0, PLP, RTS
	0x8040: {0x08, 0xc2, 0x30, 0xa2, 0x00, 0x02, 0x20, 0x80, 0x80, 0x20, 0xa0, 0x80, 0xa2, 0x02, 0x00,
		0xfc, 0x60, 0x80, 0x20, 0x20, 0x81, 0x20, 0x40, 0x81, 0x20, 0x80, 0x81, 0x20, 0xc0, 0x81, 0x28, 0x60},
	0x8060: {0xc0, 0x80, 0xe0, 0x80},
	// LDA $0002,X, CLC, ADC $0006,X, STA $0002,X, INC $0004,X, BNE +3, STZ $0008,X, RTS
	0x8080: {0xbd, 0x02, 0x00, 0x18, 0x7d, 0x06, 0x00, 0x9d, 0x02, 0x00, 0xfe, 0x04, 0x00, 0xd0, 0x03, 0x9e, 0x08, 0x00, 0x60},
	// STZ $10, then LDA $10, BEQ back, JSR $8080, RTS
	0x80a0: {0x64, 0x10, 0xa5, 0x10, 0xf0, 0xfc, 0x20, 0x80, 0x80, 0x60},
	// PHB, PHK, PLB, LDA $8060,Y, STA $12, PLB, RTS
	0x80c0: {0x8b, 0x4b, 0xab, 0xb9, 0x60, 0x80, 0x85, 0x12, 0xab, 0x60},
	// SEP #$20, LDA $12, STA $2141, REP #$20, JSR $8100, INC $14, RTS
	0x80e0: {0xe2, 0x20, 0xa5, 0x12, 0x8d, 0x41, 0x21, 0xc2, 0x20, 0x20, 0x00, 0x81, 0xe6, 0x14, 0x60},
	// LDA $14, AND #$0001, BEQ +1, PLA, RTS: back to the caller or past it
	0x8100: {0xa5, 0x14, 0x29, 0x01, 0x00, 0xf0, 0x01, 0x68, 0x60},
	// TSC, STA $16, LDA #$0480, TCS, PEA $1234, PEA $5678, LDA $16, TCS, RTS
	0x8120: {0x3b, 0x85, 0x16, 0xa9, 0x80, 0x04, 0x1b, 0xf4, 0x34, 0x12, 0xf4, 0x78, 0x56, 0xa5, 0x16, 0x1b, 0x60},
	// PEA $815F, JMP $8080: the RTS there goes to $8160
	0x8140: {0xf4, 0x5f, 0x81, 0x4c, 0x80, 0x80},
	0x8160: {0xe6, 0x18, 0x60}, // INC $18, RTS
	// LDX $1A, BEQ back, STX $1C, RTS: a wait in a wide index register
	0x8180: {0xa6, 0x1a, 0xf0, 0xfc, 0x86, 0x1c, 0x60},
	// LDA #$0480, PLY, TCS, PHY, STZ $1E, RTS: to its caller on another stack
	0x81a0: {0xa9, 0x80, 0x04, 0x7a, 0x1b, 0x5a, 0x64, 0x1e, 0x60},
	// TSC, STA $20, JSR $81A0, LDA $20, TCS, RTS
	0x81c0: {0x3b, 0x85, 0x20, 0x20, 0xa0, 0x81, 0xa5, 0x20, 0x1b, 0x60},
}

const promotedProgramConfig = "func Reset 8000 entry_mx:1,1\nfunc Main 8040 entry_mx:0,0\nfunc Object 8080 entry_mx:0,0\nfunc Wait 80A0 entry_mx:0,0\n" +
	"func Table 80C0 entry_mx:0,0\nfunc Sound 80E0 entry_mx:0,0\nfunc Skip 8100 entry_mx:0,0\nfunc Fill 8120 entry_mx:0,0\n" +
	"func Detour 8140 entry_mx:0,0\nfunc Back 8160 entry_mx:0,0\nfunc WideWait 8180 entry_mx:0,0\nfunc Stack 81A0 entry_mx:0,0\nfunc Stacks 81C0 entry_mx:0,0\n"

// TestPromotedCheck runs the comparison of runtime/tests/promoted on that
// program, for the two kinds of output and runtime.
func TestPromotedCheck(t *testing.T) {
	for _, output := range []string{"ordinary", "packed"} {
		t.Run(output, func(t *testing.T) {
			options := promotedOptions(t, promotedProgram, promotedProgramConfig)
			checkedOutput(&options, output)
			found := promotedRun(t, options)
			for _, pc := range []string{"008040", "008080", "0080A0", "0080C0", "0080E0", "008100", "008120", "008140", "008160", "008180", "0081A0", "0081C0"} {
				if reason, ok := found[pc+" M0X0"]; !ok || reason != "" {
					t.Errorf("$%s: found %v, %q, not promoted", pc, ok, reason)
				}
			}
			keepsWholePatterns(t, options)
			promotedCheck(t, filepath.Join(t.TempDir(), "build"), options, 500)
		})
	}
}

// keepsWholePatterns looks for what the ordinary bodies only do for a block as
// a whole. The cuts of a promoted body must not take that away.
func keepsWholePatterns(t *testing.T, options Options) {
	t.Helper()
	source := generated(t, options.OutputDir)
	for _, want := range []string{
		"cpu_capture_return_word(cpu, _entry_s, _return_word_s, cpu->Y, (uint8)(2u - cpu->x_flag))",
		"cpu_poll_wait(cpu, 0x008180u, (uint32)(uint16)(cpu->D + 0x1au), 2u)",
	} {
		// Once in the ordinary body, and the wait in the promoted one too.
		if n := strings.Count(source, want); n == 0 || strings.Contains(want, "poll") && n < 2 {
			t.Errorf("%d times %s", n, want)
		}
	}
}

// checkedOutput asks for a kind of output that the check can run.
func checkedOutput(options *Options, kind string) {
	options.RdnmiReadSites = true
	options.Optimization = optimization.Request{Overrides: []string{"promote-check"}}
	if kind == "ordinary" {
		return
	}
	options.CompactCode, options.Optimization.Profile = true, "shipping"
	if kind == "packed" {
		options.Optimization.Overrides = append(options.Optimization.Overrides, "packed-runs", "packed-flow", "packed-families")
	}
}

// TestPromotedRandomPrograms does the same for programs nobody wrote.
// PROMOTED_RANDOM="first count output" runs others than the first. The output
// is ordinary, compact or packed.
func TestPromotedRandomPrograms(t *testing.T) {
	first, count, output := 1, 1, "ordinary"
	if list := os.Getenv("PROMOTED_RANDOM"); list != "" {
		if n, err := fmt.Sscan(list, &first, &count, &output); n < 2 {
			t.Fatal(err)
		}
	}
	build := filepath.Join(t.TempDir(), "build")
	for seed := first; seed < first+count; seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			code, config := randomProgram(int64(seed), 40)
			options := promotedOptions(t, code, config)
			checkedOutput(&options, output)
			if _, err := Run(options); err != nil && regexp.MustCompile("ambiguous fall-through|exceeded max_insns").MatchString(err.Error()) {
				// No output supports either. In the first, statuses saved on
				// two ways meet behind a call that returns at several widths.
				t.Skip(err)
			}
			promotedRun(t, options)
			promotedCheck(t, build, options, 60)
		})
	}
}

// promotedCheck builds the comparison of runtime/tests/promoted for generated
// code and runs it. PROMOTED_CHECK_KEEP names a directory for what a failing
// one needs to be run again: the program, its generated code and the binary.
func promotedCheck(t *testing.T, build string, options Options, trials int) {
	t.Helper()
	buildPromotedCheck(t, build, options)
	found, out := runPromotedCheck(t, build, options, trials)
	if found["failed"] != 0 || found["equal"] < 1000 || found["whole"] < found["equal"]/50 {
		t.Errorf("%v\n%s", found, out)
	}
	t.Logf("%v", found)
}

func buildPromotedCheck(t *testing.T, build string, options Options, extra ...string) {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the runtime")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the check forks")
	}
	cmake, err := exec.LookPath("cmake")
	if err != nil {
		t.Skip("needs CMake")
	}
	source, err := filepath.Abs(filepath.Join("..", "..", "runtime", "tests", "promoted"))
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		append([]string{"-S", source, "-B", build, "-DGEN_DIR=" + options.OutputDir, "-DCMAKE_BUILD_TYPE=Release"}, extra...),
		{"--build", build, "--parallel", "--target", "promoted_check"},
	} {
		if out, err := exec.Command(cmake, args...).CombinedOutput(); err != nil {
			t.Fatalf("cmake %v: %v\n%s", args, err, out)
		}
	}
}

func runPromotedCheck(t *testing.T, build string, options Options, trials int) (found map[string]int, text string) {
	t.Helper()
	out, err := exec.Command(filepath.Join(build, "promoted_check"), options.ROMPath, strconv.Itoa(trials)).CombinedOutput()
	if found = endings(string(out)); found == nil {
		t.Fatalf("no result: %v\n%s", err, out)
	}
	if keep := os.Getenv("PROMOTED_CHECK_KEEP"); keep != "" && found["failed"] != 0 {
		_ = os.CopyFS(filepath.Join(keep, filepath.Base(t.Name())), os.DirFS(filepath.Dir(options.ROMPath)))
		_ = os.CopyFS(filepath.Join(keep, filepath.Base(t.Name()), "build"), os.DirFS(build))
	}
	return found, string(out)
}

// endings reads the last line of the comparison: how many cases ended in each
// way, and what ran in those that ended equal.
func endings(out string) map[string]int {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, "equal ") {
		return nil
	}
	found := map[string]int{}
	for _, m := range regexp.MustCompile(`([a-z_]+) (\d+)`).FindAllStringSubmatch(last, -1) {
		found[m[1]], _ = strconv.Atoi(m[2])
	}
	return found
}
