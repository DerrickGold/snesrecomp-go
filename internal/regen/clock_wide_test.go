package regen

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClockWideHeader(t *testing.T) {
	rows := []clockBlock{
		{clockKey: clockKey{0x8000, 0}, End: 0x8030, Ops: 32, Base: 711, Stop: true, Taken: 6, DirectPage: 6, IORebate: 8},
		{clockKey: clockKey{0x8000, 1}, End: 0x8030, Ops: 32, Base: 711, Stop: true, Taken: 6, DirectPage: 6, IORebate: 8},
		{clockKey: clockKey{0x8000, 2}, End: 0x8020, Ops: 24, Base: 530, Stop: true},
		{clockKey: clockKey{0x8050, 1}, End: 0x8060, Ops: 16, Base: 517},
	}
	h, err := clockHeader("fixture", rows)
	if err != nil {
		t.Fatal(err)
	}
	h = coarseClockHeader(h)
	prices := map[uint32]uint32{0x8000: 711, 0x8050: 517}
	got := wideClockHeader(h, prices, rows)
	if got != wideClockHeader(h, prices, rows) || strings.Count(got, "#define SR_CLOCK_WIDE 1") != 1 {
		t.Fatal("unstable wide costs")
	}
	const misses = `
        (void)cache; (void)ops;
        cost=42;
        assert(!sr_clock_wide_cost(0x1008000u,0,0,0,0,&cost));
        assert(!sr_clock_wide_cost(0x8000u,0,3,0,0,&cost));
        assert(!sr_clock_wide_cost(0x8000u,0,4,0,0,&cost));
        assert(!sr_clock_wide_cost(0x8000u,0,0,0,0,0));
        assert(!sr_clock_wide_cost(0x8050u,0,1,0,0,&cost));
        assert(!sr_clock_wide_cost(0x8100u,0,1,0,0,&cost));
        assert(cost==42);
    `
	checkClockC(t, got, misses+`
        for (unsigned mx=0; mx<3; ++mx)
        for (unsigned dp=0; dp<2; ++dp)
        for (unsigned db=0; db<256; ++db)
        for (unsigned taken=0; taken<2; ++taken) {
            uint32_t next = taken ? 0x8000u : 0x8030u, expected;
            assert(sr_clock_estimate_token(0x8000,next,mx,dp,db,&expected,&ops));
            assert(sr_clock_wide_cost(0x8000,next,mx,dp,db,&cost) && cost==expected);
        }
        assert(sr_clock_wide_cost(0x8050,0x8060,1,0,0,&cost) && cost==517);
    `)
	checkClockC(t, wideClockHeader(h, nil, rows), misses)
}

// A missing continuation or span reaching the analysis limit is not a
// complete price. Only actual checkpoints may appear in the wide table.
func TestClockWideOnlyCompleteSites(t *testing.T) {
	rows := []clockBlock{
		{clockKey: clockKey{0x8100, 0}, End: 0x8101, Ops: 1, Base: 300},
		{clockKey: clockKey{0x8101, 0}, End: 0x8102, Ops: 1, Base: 600, Stop: true},
		{clockKey: clockKey{0x8200, 0}, End: 0x8201, Ops: 1, Base: 800},
		{clockKey: clockKey{0x8300, 0}, End: 0x8301, Ops: 1, Base: 600, Stop: true},
		{clockKey: clockKey{0x8300, 1}, End: 0x8301, Ops: 1, Base: 800, Alternate: true},
	}
	for i := uint32(0); i <= coarseMaxSteps; i++ {
		rows = append(rows, clockBlock{clockKey: clockKey{0x8400 + i, 0}, End: 0x8401 + i, Ops: 1, Base: 14, Stop: i == coarseMaxSteps})
	}
	sites := map[uint32]bool{0x8100: true, 0x8200: true, 0x8300: true, 0x8400: true}
	costs := map[uint32]uint32{}
	tags := map[uint32]uint8{}
	priceCoarse(rows, sites, tags, nil, costs)
	if len(costs) != 1 || costs[0x8100] != 900 || tags[0x8100] != 0 {
		t.Fatalf("wide table should cover only the complete head and its fallthrough: %v", costs)
	}
}

func TestClockWideOptIn(t *testing.T) {
	// 40 LDA immediate instructions plus RTS cost 682 master clocks.
	code := append(bytes.Repeat([]byte{0xa9, 0x15}, 40), 0x60)
	for _, packed := range []bool{false, true} {
		o := promotedOptions(t, map[uint32][]byte{0x8000: code}, "func Start 8000 entry_mx:1,1\n")
		o.PromotedReport = ""
		o.ClockHeader = filepath.Join(t.TempDir(), "costs.h")
		o.ClockWide = true
		o.ClockHints = true
		o.CompactCode = packed
		if packed {
			o.Optimization.Overrides = []string{"packed-runs"}
		}
		if _, err := Run(o); err == nil || !strings.Contains(err.Error(), "--clock-wide requires --clock-coarse") {
			t.Fatalf("wide without coarse: %v", err)
		}
		o.ClockCoarse = true
		run := func(on bool) (string, string) {
			t.Helper()
			o.ClockWide = on
			if _, err := Run(o); err != nil {
				t.Fatal(err)
			}
			h, err := os.ReadFile(o.ClockHeader)
			if err != nil {
				t.Fatal(err)
			}
			return outputOf(t, o), string(h)
		}
		plain, ordinary := run(false)
		program, header := run(true)
		if plain != program || strings.Contains(ordinary, "SR_CLOCK_WIDE") || !strings.Contains(header, "#define SR_CLOCK_WIDE 1") {
			t.Fatalf("wide costs should change only the selected header (packed=%v)", packed)
		}
		checkClockC(t, header, `
            check(0x8000,0,3,0,0,682,41);
            assert(sr_clock_wide_cost(0x8000u,0,3,0,0,&cost) && cost == 682);
        `)
		if back, h := run(false); back != plain || h != ordinary {
			t.Fatal("stale extended clocks after disabling wide mode")
		}
	}
}
