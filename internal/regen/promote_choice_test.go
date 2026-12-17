package regen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// choiceProgram starts up once and then has work of every frame: Busy runs in
// a loop of Frame, Once only before the main loop.
var choiceProgram = map[uint32][]byte{
	// CLC, XCE, REP #$30, LDX #$1FFF, TXS, JSR Once, loop: JSR Frame, BRA loop
	0x8000: {0x18, 0xfb, 0xc2, 0x30, 0xa2, 0xff, 0x1f, 0x9a, 0x20, 0x80, 0x81, 0x20, 0x00, 0x81, 0x80, 0xfb},
	// LDX #$0008, loop: JSR Busy, DEX, BNE loop, RTS
	0x8100: {0xa2, 0x08, 0x00, 0x20, 0x40, 0x81, 0xca, 0xd0, 0xfa, 0x60},
	0x8140: {0xa5, 0x10, 0x18, 0x65, 0x12, 0x85, 0x10, 0x60}, // LDA $10, CLC, ADC $12, STA $10, RTS
	// LDA #$1234, STA $10, STA $12, STA $14, STA $16, STA $18, RTS
	0x8180: {0xa9, 0x34, 0x12, 0x85, 0x10, 0x85, 0x12, 0x85, 0x14, 0x85, 0x16, 0x85, 0x18, 0x60},
}

const choiceConfig = "func Reset 8000 entry_mx:1,1\nfunc Frame 8100 entry_mx:0,0\nfunc Busy 8140 entry_mx:0,0\nfunc Once 8180 entry_mx:0,0\n"

func TestPromoteBudgetAndList(t *testing.T) {
	number := func(n int) *int { return &n }
	const budget, list = "left_out:budget", "left_out:list"
	for _, c := range []struct {
		name   string
		budget *int
		list   string
		// What became of Frame, Busy and Once.
		frame, busy, once string
	}{
		{"no choice", nil, "", "", "", ""},
		{"room for what runs most", number(5), "", budget, "", budget},
		{"room for the work of every frame", number(10), "", "", "", budget},
		{"room for all", number(100), "", "", "", ""},
		{"none", number(0), "", budget, budget, budget},
		{"one left out", nil, "# a comment\n- 00:8140 M0X0\n", "", list, ""},
		{"only one", number(0), "+ 008180\n", budget, budget, ""},
		{"one first and one never", number(12), "+ 008180 # startup\n- 008140\n", "", list, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			options := promotedOptions(t, choiceProgram, choiceConfig)
			options.Optimization.Overrides = []string{"promote-state"}
			options.PromoteBudget = c.budget
			if c.list != "" {
				options.PromoteList = filepath.Join(t.TempDir(), "list.txt")
				if err := os.WriteFile(options.PromoteList, []byte(c.list), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			found := promotedRun(t, options)
			for name, want := range map[string]string{"008100 M0X0": c.frame, "008140 M0X0": c.busy, "008180 M0X0": c.once} {
				if found[name] != want {
					t.Errorf("%s: got %q, want %q", name, found[name], want)
				}
			}
		})
	}
	for _, bad := range []string{"* 8140", "+ 8140", "+ 008140\n- 008140 M1X0"} {
		options := promotedOptions(t, choiceProgram, choiceConfig)
		options.Optimization.Overrides = []string{"promote-state"}
		options.PromoteList = filepath.Join(t.TempDir(), "list.txt")
		if err := os.WriteFile(options.PromoteList, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Run(options); err == nil || !strings.Contains(err.Error(), "--promote-list") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

// TestPromoteBudgetCountsSharedCode has two routines with a common end, which
// gets a body of its own. The budget is for all of them.
func TestPromoteBudgetCountsSharedCode(t *testing.T) {
	code := map[uint32][]byte{
		0x8000: {0x18, 0xfb, 0xc2, 0x30, 0x20, 0x00, 0x81, 0x20, 0x40, 0x81, 0x80, 0xf8},
		// LDA $10, STA $12, LDA $14, STA $16, JMP $8180, and the same with others
		0x8100: {0xa5, 0x10, 0x85, 0x12, 0xa5, 0x14, 0x85, 0x16, 0x4c, 0x80, 0x81},
		0x8140: {0xa5, 0x20, 0x85, 0x22, 0xa5, 0x24, 0x85, 0x26, 0x4c, 0x80, 0x81},
	}
	for i := range 24 { // INC $30 to $5E, RTS
		code[0x8180] = append(code[0x8180], 0xe6, byte(0x30+2*i))
	}
	code[0x8180] = append(code[0x8180], 0x60)
	fast := func(budget *int) int {
		options := promotedOptions(t, code, "func Reset 8000 entry_mx:1,1\nfunc One 8100 entry_mx:0,0\nfunc Two 8140 entry_mx:0,0\n")
		options.Optimization.Overrides, options.PromotedReport = []string{"promote-state"}, ""
		options.PromoteBudget, options.ProgramReport = budget, filepath.Join(t.TempDir(), "program.json")
		if _, err := Run(options); err != nil {
			t.Fatal(err)
		}
		n, shared := 0, 0
		for _, r := range readProgramReport(t, options.ProgramReport).Routines {
			n += r.FastInstructions
			if r.SharedPart {
				shared += r.FastInstructions
			}
		}
		if budget == nil && shared == 0 {
			t.Fatal("the routines share no code, so this tests nothing")
		}
		return n
	}
	all := fast(nil)
	for _, budget := range []int{all, all - 1, all - 10, 12} {
		if n := fast(&budget); n > budget || budget == all && n != all {
			t.Errorf("budget %d of %d: %d instructions", budget, all, n)
		}
	}
}

// TestPromotedChoiceCheck compares the bodies where fast and ordinary routines
// call each other.
func TestPromotedChoiceCheck(t *testing.T) {
	for _, output := range []string{"ordinary", "packed"} {
		for _, list := range []string{"- 008140\n", "- 008100\n- 0081A0\n"} {
			t.Run(output+" "+strings.ReplaceAll(strings.TrimSpace(list), "\n", " "), func(t *testing.T) {
				options := promotedOptions(t, composedProgram, "func Reset 8000 entry_mx:1,1\nfunc Main 8040 entry_mx:0,0\nfunc Caller 8100 entry_mx:0,0\n"+
					"func Child 8140 entry_mx:0,0\nfunc Nested 8180 entry_mx:0,0\nfunc Deep 81A0 entry_mx:0,0\n")
				checkedOutput(&options, output)
				options.PromoteList = filepath.Join(t.TempDir(), "list.txt")
				if err := os.WriteFile(options.PromoteList, []byte(list), 0o600); err != nil {
					t.Fatal(err)
				}
				promotedRun(t, options)
				build := filepath.Join(t.TempDir(), "build")
				buildPromotedCheck(t, build, options)
				sums, out := runPromotedCheck(t, build, options, 400)
				if sums["failed"] != 0 || sums["equal"] < 1000 || sums["whole"] == 0 {
					t.Fatalf("%v\n%s", sums, out)
				}
			})
		}
	}
}
