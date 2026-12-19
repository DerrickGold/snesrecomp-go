package regen

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestClockCoarse(t *testing.T) {
	opts := promotedOptions(t, map[uint32][]byte{
		0x8000: {0xa5, 0x12, 0x69, 0x14, 0x85, 0x16, 0x60}, // LDA dp; ADC #; STA dp; RTS
		0x8010: {0xa9, 0xa5, 0x8d, 0x18, 0x21, 0x60},       // LDA #; STA $2118; RTS
		0x8020: {0x9d, 0, 0, 0x60},                         // STA $0000,X with 16-bit X
		0x8030: {0xc2, 0x04, 0x60},                         // REP #$04
		0x8040: {0xe2, 0x04, 0x60},                         // SEP #$04
		0x8050: {0xc2, 0x10, 0x9d, 0, 0, 0x60},             // REP #$10; STA $0000,X
		0x8060: {0xe2, 0x10, 0x9d, 0, 0, 0x60},             // SEP #$10; STA $0000,X
	}, `func Entry 8000 entry_mx:1,1
func VramWrite 8010 entry_mx:1,1
func WideIndex 8020 entry_mx:1,0
func ClearIRQMask 8030 entry_mx:1,1
func SetIRQMask 8040 entry_mx:1,1
func WidenIndex 8050 entry_mx:1,1
func NarrowIndex 8060 entry_mx:1,0
`)
	opts.PromotedReport = ""
	opts.ClockHeader = filepath.Join(t.TempDir(), "clocks.h")
	opts.ClockReport = filepath.Join(t.TempDir(), "clocks.json")
	opts.ClockCoarse = true
	if _, err := Run(opts); err == nil || !strings.Contains(err.Error(), "--clock-coarse requires --clock-hints") {
		t.Fatalf("coarse without hints: %v", err)
	}
	opts.ClockHints = true
	opts.ClockWindows = true
	if _, err := Run(opts); err == nil {
		t.Fatal("coarse with windows was accepted")
	}
	opts.ClockWindows = false
	run := func(coarse bool) (string, string) {
		t.Helper()
		opts.ClockCoarse = coarse
		if _, err := Run(opts); err != nil {
			t.Fatal(err)
		}
		header, err := os.ReadFile(opts.ClockHeader)
		if err != nil {
			t.Fatal(err)
		}
		return outputOf(t, opts), string(header)
	}
	hinted, _ := run(false)
	got, header := run(true)
	if !strings.Contains(header, "#define SR_CLOCK_COARSE 1") || !strings.Contains(header, "hint = 0;") {
		t.Fatal("coarse header lacks the cost helper or still reads hints")
	}
	data, err := os.ReadFile(opts.ClockReport)
	if err != nil {
		t.Fatal(err)
	}
	var rows clockReport
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	var c strings.Builder
	for _, want := range []struct {
		pc    uint32
		mx    uint8
		exact bool
	}{
		{0x8000, 3, false}, {0x8010, 3, true}, {0x8020, 2, true},
		{0x8030, 3, true}, {0x8040, 3, true}, {0x8050, 3, true}, {0x8060, 2, false},
	} {
		var cost uint32
		for _, r := range rows.Blocks {
			if r.PC == want.pc && r.MX == want.mx {
				cost = r.Base - r.IORebate // one row ending in RTS
			}
		}
		tag := (cost + 2) / 4
		if want.exact {
			tag |= coarseExact
		}
		token := want.pc | tag<<24
		if cost == 0 || !strings.Contains(got, fmt.Sprintf("cpu_trace_block_clocked(cpu, 0x%08Xu);", token)) {
			t.Fatalf("missing coarse token %08X for $%04X", token, want.pc)
		}
		fmt.Fprintf(&c, "assert(sr_clock_coarse_clocks(0x%08Xu) == %du);\n", token, (cost+2)/4*4)
		fmt.Fprintf(&c, "assert(sr_clock_estimate_token(0x%08Xu,0,%d,0,0,&cost,&ops));\n", token, want.mx)
		fmt.Fprintf(&c, "{ uint32_t a = cost, b = ops; check(%du,0,%d,0,0,a,b); }\n", want.pc, want.mx)
	}
	checkClockC(t, header, c.String())
	if again, _ := run(false); again != hinted {
		t.Fatal("turning --clock-coarse off did not restore the hinted program")
	}
	strip := func(s string) string { return clockToken.ReplaceAllString(s, "0x__$1u") }
	if strip(got) != strip(hinted) {
		t.Fatal("--clock-coarse changed more than the token high bytes")
	}
}

func TestCoarseClockSharedToken(t *testing.T) {
	decoded := clockBlock{clockKey: clockKey{0x8000, 3}, Stop: true, Base: 40}
	wide := clockBlock{clockKey: clockKey{0x8000, 2}, Stop: true, Base: 48, Alternate: true, device: true}
	for _, rows := range [][]clockBlock{{decoded, wide}, {wide, decoded}} {
		tags := map[uint32]uint8{}
		coarseClockTags(rows, nil, tags)
		if tags[0x8000] != coarseExact|10 {
			t.Fatalf("expected decoded price and alternate device flag, got %v", tags)
		}
	}
}

func TestCoarseClockTagsFollowFallthrough(t *testing.T) {
	rows := []clockBlock{
		{clockKey: clockKey{0x8000, 3}, End: 0x8004, ExitMX: 3, Ops: 2, Base: 40},
		{clockKey: clockKey{0x8004, 3}, End: 0x8008, ExitMX: 3, Ops: 2, Base: 40, device: true},
		{clockKey: clockKey{0x8008, 3}, End: 0x800a, ExitMX: 3, Ops: 1, Base: 16, Stop: true, Taken: 6},
	}
	tags := map[uint32]uint8{}
	coarseClockTags(rows, map[uint32]bool{0x8008: true}, tags)
	// 8000 runs into 8004 (no checkpoint there) and stops before 8008.
	if tags[0x8000] != coarseExact|20 || tags[0x8004] != coarseExact|10 || tags[0x8008] != 5 {
		t.Fatalf("tags %v", tags)
	}
	rows[0].Base = 600
	tags = map[uint32]uint8{}
	coarseClockTags(rows, nil, tags)
	if _, ok := tags[0x8000]; ok {
		t.Fatal("a block over 508 clocks received a coarse cost")
	}
}

var clockToken = regexp.MustCompile(`0x[0-9A-F]{2}([0-9A-F]{6})u`)
