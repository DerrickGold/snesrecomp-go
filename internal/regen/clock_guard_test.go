package regen

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func guardRow(t *testing.T, start uint32, mx uint8, code ...byte) clockBlock {
	t.Helper()
	r := clockBlock{clockKey: clockKey{start, mx}, ExitMX: mx, End: start}
	p := ir.NewClockProof()
	for len(code) > 0 {
		i, err := cpu65816.Decode(code, 0, uint16(r.End), byte(start>>16), r.ExitMX>>1, r.ExitMX&1)
		if err != nil {
			t.Fatal(err)
		}
		r.add(i, true, &p)
		code = code[i.Length:]
	}
	return r
}

func TestClockGuardProof(t *testing.T) {
	for _, test := range []struct {
		name   string
		mx     uint8
		data   []byte
		exact  bool
		inputs uint8
		limit  uint16
	}{
		{"direct-last", 0, []byte{0xb5, 0xff}, false, ir.ClockD | ir.ClockX, 0x1eff},
		{"direct-byte", 3, []byte{0xb5, 0xff}, false, ir.ClockD | ir.ClockX, 0x1f00},
		{"narrow-live-in", 3, []byte{0xbd, 0, 0, 0xa0, 1, 0x60}, false, ir.ClockX, 0x1fff},
		{"narrow-rewritten", 3, []byte{0xa2, 0x7f, 0xbd, 0, 0, 0x60}, false, 0, 0},
		{"abs-word", 0, []byte{0xb9, 0, 0}, false, ir.ClockY, 0x1ffe},
		{"rom-cross", 0, []byte{0xbd, 0, 0xf8}, false, ir.ClockX, 0x7fe},
		{"index-reloaded", 0, []byte{0xa6, 0x04, 0xbd, 0, 0}, true, 0, 0},
		{"index-transfer", 0, []byte{0xaa, 0xbd, 0, 0}, false, ir.ClockA, 0x1ffe},
		{"constant", 0, []byte{0xa2, 0x0f, 0, 0xbd, 0, 0}, false, 0, 0},
		{"mask", 0, []byte{0x29, 0xff, 0, 0xaa, 0xbd, 0, 0}, false, 0, 0},
		{"mask-high-byte", 2, []byte{0x29, 0x3f, 0xaa, 0xbd, 0, 0}, true, 0, 0},
		{"D-changed", 0, []byte{0x5b, 0xb5, 8}, true, 0, 0},
		{"DB-changed", 0, []byte{0xab, 0xad, 0x14, 0x42}, true, 0, 0},
		{"math-result", 0, []byte{0xad, 0x16, 0x42}, false, ir.ClockDB, 65535},
		{"math-write", 0, []byte{0x8d, 2, 0x42}, false, ir.ClockDB, 65535},
		{"math-long", 0, []byte{0x8f, 2, 0x42, 0x80}, false, 0, 0},
		{"math-long-device", 0, []byte{0x8f, 2, 0x42, 0x70}, true, 0, 0},
		{"math-word-spill", 0, []byte{0x8d, 6, 0x42}, true, 0, 0},
		{"math-result-spill", 0, []byte{0xad, 0x17, 0x42}, true, 0, 0},
		{"wrong-direction", 2, []byte{0xad, 2, 0x42}, true, 0, 0},
		{"rmw", 2, []byte{0xee, 2, 0x42}, true, 0, 0},
		{"irq", 2, []byte{0x58}, true, 0, 0},
		{"indirect", 2, []byte{0xb1, 2}, true, 0, 0},
		{"jump-table", 0, []byte{0x7c, 0, 0}, true, 0, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := guardRow(t, 0x8000, test.mx, test.data...)
			if !r.device || r.safety.Exact != test.exact || r.safety.Guard.Inputs != test.inputs || r.safety.Guard.Limit != test.limit {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestClockGuardJoins(t *testing.T) {
	price := func(rows ...clockBlock) (uint8, ir.ClockGuard) {
		tags := map[uint32]uint8{}
		g := map[uint32]ir.ClockGuard{}
		priceCoarse(rows, map[uint32]bool{0x8000: true}, tags, g, nil)
		return tags[0x8000], g[0x8000]
	}
	// MVN can leave X=0x219 even at X=1. D=0x1e00, operand=0xff
	// would then write $2118. The immediate LDY excludes X=0.
	narrow := guardRow(t, 0x8000, 3, 0x95, 0xff, 0xa0, 1, 0x60)
	if tag, g := price(narrow); tag&coarseExact == 0 || g.Inputs != ir.ClockD|ir.ClockX || g.Limit >= 0x1e00+0x219 {
		t.Fatal("narrow live-in incorrectly trusted", tag, g)
	}
	suffix := guardRow(t, 0x8000, 2, 0xea)
	suffix.Alternate = true
	for _, head := range []clockBlock{narrow, guardRow(t, 0x8000, 3, 0x60)} {
		if tag, g := price(head, suffix); tag != coarseExact|uint8((head.Base+2)/4) || g.Inputs != 0 {
			t.Fatal("incomplete alternate must settle without changing the charge", tag, g)
		}
	}
	a := guardRow(t, 0x8000, 2, 0x8d, 0x06, 0x42, 0x60)
	b := guardRow(t, 0x8000, 0, 0x8d, 0x06, 0x42, 0x60)
	b.Alternate = true
	if _, g := price(a); g.Inputs != ir.ClockDB {
		t.Fatal(g)
	}
	if tag, g := price(a, b); tag&coarseExact == 0 || g.Inputs != 0 {
		t.Fatal("a wide alternate spills into the IRQ registers", tag, g)
	}
	for _, op := range []byte{0xe8, 0xea} {
		a = guardRow(t, 0x8000, 0, op)
		b = guardRow(t, 0x8001, 0, 0xbd, 0, 0, 0x60)
		tag, g := price(a, b)
		if tag&coarseExact == 0 || (g.Inputs == ir.ClockX) != (op == 0xea) {
			t.Fatalf("unsafe guard across %02x: %x %+v", op, tag, g)
		}
	}
}

func TestClockGuardGeneration(t *testing.T) {
	o := promotedOptions(t, map[uint32][]byte{0x8000: {0xbd, 0, 0, 0x60}, 0x8010: {0x8d, 0x02, 0x42, 0x60}, 0x8020: {0x8d, 0x00, 0x42, 0x60}},
		"func ReadIndex 8000 entry_mx:0,0\nfunc Math 8010 entry_mx:0,0\nfunc IRQ 8020 entry_mx:0,0\n")
	o.PromotedReport = ""
	o.ClockHeader = filepath.Join(t.TempDir(), "price.h")
	o.ClockHints = true
	o.ClockGuards = true
	if _, err := Run(o); err == nil {
		t.Fatal("unguarded options")
	}
	o.ClockCoarse = true
	for _, packed := range []bool{false, true} {
		o.CompactCode = packed
		if packed {
			o.Optimization.Overrides = []string{"packed-runs"}
		}
		run := func(enabled bool) string {
			o.ClockGuards = enabled
			if _, err := Run(o); err != nil {
				t.Fatal(err)
			}
			return outputOf(t, o)
		}
		before := run(false)
		after := run(true)
		if strings.Contains(before, "? 0x7fffffffu") || !strings.Contains(after, "cpu->X <= 8190u") || !strings.Contains(after, "cpu->DB & 0x7fu") || strings.Count(after, "? 0x7fffffffu") != 2 {
			t.Fatalf("unexpected guard count (packed=%v): %d", packed, strings.Count(after, "? 0x7fffffffu"))
		}
		if run(false) != before {
			t.Fatal("guard affected subsequent output")
		}
		if packed {
			if err := os.WriteFile(filepath.Join(o.ConfigDir, "compact-hot-pcs.txt"), []byte("008010\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if text := run(true); strings.Contains(text, "008000u & (") || !strings.Contains(text, "008010u & (") {
				t.Fatal("profile should select which literal checkpoints inline tests")
			}
		}
		for _, pc := range []uint32{0x8000, 0x8010} {
			if !strings.Contains(after, fmt.Sprintf("%06Xu & (", pc)) {
				t.Fatalf("missing guarded token for %x", pc)
			}
		}
	}
}

func TestSharedClockRecords(t *testing.T) {
	block := func(pc int) string {
		s := fmt.Sprintf("  L_%04X_M0X0:\n    cpu_trace_block(cpu, 0x%06X);\n    WatchdogCheck();\n", pc, pc)
		// Data addresses coincide with trace PCs at every site. Only the
		// checkpoint argument may be widened and charged.
		for range 16 {
			s += fmt.Sprintf("    cpu_write8(cpu, 0x00, (uint16)(0x%04X), cpu->A);\n", pc)
		}
		return s + "    goto L_done;\n}\n"
	}
	files := map[string]string{"a.c": block(0x8000), "b.c": block(0x8100)}
	calls := make(emitter.SharedClockSites)
	h, body := make(emitter.CompactDefinitions).ShareBlocksWithClocks(files, false, calls)
	if !strings.Contains(h, "uint16 v0;") || !strings.Contains(body, "(uint16)(args->v0)") || len(calls) != 1 {
		t.Fatalf("%s\n%s", h, body)
	}
	tags := map[uint32]uint8{0x8000: 10, 0x8100: 10}
	rows := []clockBlock{{clockKey: clockKey{PC: 0x8000}, Base: 40, Stop: true}, {clockKey: clockKey{PC: 0x8100}, Base: 40, Stop: true}}
	price := func() string { return calls.Price(body, fixedSharedTags(rows, nil, tags)) }
	if !strings.Contains(price(), "cpu_trace_block_clocked(cpu, args->v0 | 0x0A000000u);") || !strings.Contains(price(), "(uint16)(args->v0)") {
		t.Fatal(price())
	}
	// A branch price rounded to exactly the same tag still depends on
	// its exit. It must continue through the full estimator.
	rows[0].Taken = 6
	if price() != body {
		t.Fatal("shared branch got a rounded price")
	}
	rows[0].Taken = 0
	rows = append(rows, clockBlock{clockKey: clockKey{0x8100, 1}, Base: 38, Stop: true, Alternate: true})
	if price() != body {
		t.Fatal("ignored alternate exit price")
	}
}

func TestClockCountersRequireFullHistory(t *testing.T) {
	o := promotedOptions(t, map[uint32][]byte{0x8000: {0xca, 0xd0, 0xfd, 0x60}}, "func Delay 8000 entry_mx:1,0\n")
	o.PromotedReport = ""
	o.ClockHeader = filepath.Join(t.TempDir(), "price.h")
	o.CompactCode, o.ClockHints, o.ClockCounters = true, true, true
	o.Optimization.Profile = "shipping"
	o.Optimization.Overrides = []string{"loops", "entries"}
	if _, err := Run(o); err == nil || !strings.Contains(err.Error(), "-fno-entries") {
		t.Fatalf("incompatible entry elision: %v", err)
	}
	o.Optimization.Overrides = []string{"loops", "no-entries"}
	if _, err := Run(o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(outputOf(t, o), "sr_clock_try_loop(") {
		t.Fatal("counter helper missing with full block history")
	}
}
