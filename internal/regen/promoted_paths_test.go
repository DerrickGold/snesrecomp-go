package regen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Loop calls a leaf with three overlapping reads from one indexed record.
// Random entry state also exercises fallback through RAM and wrapped banks.
func TestPromotedLeafRecords(t *testing.T) {
	code := map[uint32][]byte{
		0x8000: {0x18, 0xfb, 0xc2, 0x30, 0xa2, 0xff, 0x1f, 0x9a, 0x20, 0, 0x81, 0x80, 0xfb},
		0x8100: {0xa2, 4, 0, 0xa0, 0, 0, 0x20, 0x40, 0x81, 0xb9, 2, 0x90, 0x85, 0x16, 0xc8, 0xca, 0xd0, 0xf4, 0x60},
		0x8140: {0xb9, 1, 0x90, 0x85, 0x10, 0xb9, 2, 0x90, 0x85, 0x12, 0xb9, 3, 0x90, 0x85, 0x14, 0x60},
		0x9000: {0x13, 0x67, 0x88, 0xfe, 0x12, 0x46, 0x74, 0x52, 0x42},
	}
	const cfg = "func Reset 8000 entry_mx:1,1\nfunc Loop 8100 entry_mx:0,0\nfunc Load 8140 entry_mx:0,0\n"
	for _, tc := range []struct {
		pass         string
		leaf, record bool
	}{
		{"", false, false}, {"promote-leaves", true, false}, {"promote-records", false, true},
	} {
		var flags []string
		if tc.pass != "" {
			flags = []string{tc.pass}
		}
		_, dir := promotedFixture(t, code, cfg, flags...)
		c := generated(t, dir)
		if strings.Contains(c, "SR_PROMOTED_LEAF int") != tc.leaf || strings.Contains(c, "sr_bus_peek_rom_span(") != tc.record {
			t.Errorf("unexpected output for %q", tc.pass)
		}
	}
	options := promotedOptions(t, code, cfg)
	checkedOutput(&options, "packed")
	options.Optimization.Overrides = append(options.Optimization.Overrides, "promote-leaves", "promote-records")
	promotedRun(t, options)
	c := generated(t, options.OutputDir)
	for _, want := range []string{"SR_PROMOTED_LEAF int", "y <= 0x6ffbu", "sr_bus_peek_rom_span(", "sr_ram16(record + 1)", "sp[-1] = 0x08u;", "ready ? sr_ram16(saved + 1)"} {
		if !strings.Contains(c, want) {
			t.Errorf("missing %s", want)
		}
	}
	if t.Failed() {
		return
	}
	build := filepath.Join(t.TempDir(), "build")
	buildPromotedCheck(t, build, options)
	sums, out := runPromotedCheck(t, build, options, 100)
	if sums["failed"] != 0 || sums["equal"] == 0 {
		t.Fatalf("%v %.500s", sums, out)
	}
}

// One arm returns directly and the other calls an unpromoted routine.
// Only the first arm may finish without opening the activation.
func TestPromotedGuardedReturn(t *testing.T) {
	code := map[uint32][]byte{
		0x8000: {0x18, 0xfb, 0xc2, 0x30, 0xa2, 0xff, 0x1f, 0x9a, 0x20, 0, 0x81, 0x80, 0xfb},
		0x8100: {0x20, 0x40, 0x81, 0x85, 0x20, 0x60},
		0x8140: {0xa5, 0x10, 0x29, 1, 0, 0xf0, 3, 0x20, 0x80, 0x81, 0x60},
		0x8180: {0xe6, 0x18, 0x60},
	}
	const cfg = "func Reset 8000 entry_mx:1,1\nfunc Caller 8100 entry_mx:0,0\nfunc Test 8140 entry_mx:0,0\nfunc Other 8180 entry_mx:0,0\n"
	run := func(want bool) Options {
		options := promotedOptions(t, code, cfg)
		checkedOutput(&options, "packed")
		options.Optimization.Overrides = append(options.Optimization.Overrides, "promote-returns")
		options.PromoteList = filepath.Join(t.TempDir(), "list")
		if err := os.WriteFile(options.PromoteList, []byte("- 008180\n"), 0600); err != nil {
			t.Fatal(err)
		}
		found := promotedRun(t, options)
		c := generated(t, options.OutputDir)
		if strings.Contains(c, "sr_promoted_call_guarded(") != want {
			t.Fatalf("guarded return want %t, got %v", want, found)
		}
		return options
	}
	options := run(true)
	code[0x8140] = append([]byte{0xe6, 0x18}, code[0x8140]...)
	run(false)
	build := filepath.Join(t.TempDir(), "build")
	buildPromotedCheck(t, build, options)
	sums, out := runPromotedCheck(t, build, options, 100)
	if sums["failed"] != 0 || sums["equal"] == 0 {
		t.Fatalf("%v %.500s", sums, out)
	}
}

func TestPromotedPredictedDispatch(t *testing.T) {
	code := map[uint32][]byte{
		0x8000: {0x18, 0xfb, 0xc2, 0x30, 0xa2, 0xff, 0x1f, 0x9a, 0x20, 0, 0x81, 0x80, 0xfb},
		// Index zero is predicted, two must still follow its own pointer.
		0x8100: {0xa5, 0x10, 0x29, 2, 0, 0xaa, 0x7c, 0, 0x84},
		// Reload a dynamic index before the contiguous STZ sequence.
		0x8140: {0xa6, 0x20, 0x74, 0, 0x74, 2, 0x74, 4, 0x74, 6, 0xe6, 0x10, 0x60},
		0x8180: {0xe6, 0x12, 0x60},
		0x8400: {0x40, 0x81, 0x80, 0x81},
	}
	const cfg = "func Reset 8000 entry_mx:1,1\nfunc Dispatch 8100 entry_mx:0,0\nfunc First 8140 entry_mx:0,0\nfunc Other 8180 entry_mx:0,0\n"
	options := promotedOptions(t, code, cfg)
	checkedOutput(&options, "packed")
	options.Optimization.Overrides = append(options.Optimization.Overrides, "promote-dispatch")
	found := promotedRun(t, options)
	c := generated(t, options.OutputDir)
	if !strings.Contains(c, " > 0x1ff8u") {
		t.Fatal("missing whole-range test for four adjacent word stores")
	}
	if !strings.Contains(c, "sr_promoted_try_jump(cpu, target, &sr_promoted_008140_m0x0_entry)") || !strings.Contains(c, "sr_promoted_jump(cpu, target,") {
		t.Fatalf("expected guarded target and fallback, got %v", found)
	}
	build := filepath.Join(t.TempDir(), "build")
	buildPromotedCheck(t, build, options)
	sums, out := runPromotedCheck(t, build, options, 100)
	if sums["failed"] != 0 || sums["equal"] == 0 {
		t.Fatalf("%v %.500s", sums, out)
	}
	// INX between two pairs invalidates a range proved at the first store.
	code[0x8140] = []byte{0xa6, 0x20, 0x74, 0, 0x74, 2, 0xe8, 0x74, 4, 0x74, 6, 0xe6, 0x10, 0x60}
	_, dir := promotedFixture(t, code, cfg, "promote-dispatch")
	split := generated(t, dir)
	if strings.Contains(split, " > 0x1ff8u") || strings.Contains(split, " > 0x1ffau") {
		t.Fatal("combined stores across an index change")
	}
}
