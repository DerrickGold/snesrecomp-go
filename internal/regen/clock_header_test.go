package regen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestClockHeader(t *testing.T) {
	for _, compact := range []bool{false, true} {
		opts := promotedOptions(t, choiceProgram, choiceConfig)
		opts.CompactCode = compact
		opts.PromotedReport = ""
		before, err := Run(opts)
		if err != nil {
			t.Fatal(err)
		}
		plain := outputOf(t, opts)
		opts.ClockHeader = filepath.Join(opts.OutputDir, "clocks.h")
		opts.ClockReport = filepath.Join(t.TempDir(), "clocks.json")
		run := func() []byte {
			t.Helper()
			if _, err := Run(opts); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(opts.ClockHeader)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Replace(outputOf(t, opts), "clocks.h\n"+string(data), "", 1) != plain {
				t.Fatal("clock header changed generated program")
			}
			return data
		}
		data := run()
		opts.Jobs = 1
		if !bytes.Equal(data, run()) || !bytes.Contains(data, []byte(before.SemanticSourceSHA256)) {
			t.Fatal("non-deterministic clock header or missing provenance")
		}
		report, err := os.ReadFile(opts.ClockReport)
		if err != nil {
			t.Fatal(err)
		}
		var decoded clockReport
		if err := json.Unmarshal(report, &decoded); err != nil {
			t.Fatal(err)
		}
		var code strings.Builder
		for _, row := range decoded.Blocks {
			// Exact fallthrough stops on this row, even without a transfer.
			fmt.Fprintf(&code, "check(%du,%du,%du,1,0x80,%du,%du);\n", row.PC, row.End, row.MX, row.Base+row.DirectPage-row.IORebate, row.Ops)
		}
		if code.Len() == 0 {
			t.Fatal("no clock rows")
		}
		checkClockC(t, string(data), code.String())
	}
}

func TestDirectClockCostLimits(t *testing.T) {
	rows := []clockBlock{
		{clockKey: clockKey{0, 0}, End: 511, Base: 8191, Ops: 255, DirectPage: 255, IORebate: 255, Stop: true, Taken: 6},
	}
	h, err := clockHeader("largest word", rows)
	if err != nil || !strings.Contains(h, "sr_clock_words[][4]") {
		t.Fatalf("missing direct costs: %v", err)
	}
	checkClockC(t, h, `
    check(0,511,0,1,0,8191,255);
    check(0,511,0,0,128,7936,255);
    check(0,512,0,1,64,8452,255);
    check(0,511,0,0,255,8191,255);
    check(0,511,0,255,255,8446,255);
    check(0,511,0,128,0x80,8191,255);
    miss(0,1);
    assert(sr_clock_estimate_token(1u<<24,0,0,0,64,&cost,&ops) && cost==8197 && ops==255);`)
	for _, field := range []string{"cost", "length", "ops", "direct", "io"} {
		row := rows[0]
		switch field {
		case "cost":
			row.Base++
		case "length":
			row.End++
		case "ops":
			row.Ops++
		case "direct":
			row.DirectPage++
		case "io":
			row.IORebate++
		}
		h, err = clockHeader("fallback", []clockBlock{row})
		if err != nil || strings.Contains(h, "sr_clock_words[][4]") {
			t.Fatalf("failed fallback for %s: %v", field, err)
		}
		checkClockC(t, h, fmt.Sprintf("check(0,0,0,1,0,%d,%d);", row.Base+6+row.DirectPage-row.IORebate, row.Ops))
	}
	var costs []clockCost
	for i := 0; i <= 128; i++ {
		costs = append(costs, clockCost{base: 256, io: uint32(i), ops: 1, length: 1})
	}
	if directClockCosts(nil, costs[:128]) == "" || directClockCosts(nil, costs) != "" {
		t.Fatal("fee index must fit seven bits")
	}
}

func TestClockHeaderOutputPaths(t *testing.T) {
	opts := promotedOptions(t, choiceProgram, choiceConfig)
	opts.PromotedReport = ""
	foreign := filepath.Join(t.TempDir(), "other.h")
	if err := os.WriteFile(foreign, []byte("/* source */"), 0600); err != nil {
		t.Fatal(err)
	}
	reserved := filepath.Join(t.TempDir(), "future.h")
	opts.ReservedPaths = []string{reserved}
	for _, path := range []string{foreign, reserved, opts.ROMPath, "x.cfg", "x.c", "compact_v2.h", "promoted_v2.h", "script_calls.h", "funcs.h"} {
		opts.ClockHeader = path
		if err := opts.validateReportPaths(); err == nil {
			t.Fatalf("accepted conflicting path %s", path)
		}
	}
	opts.ClockHeader = filepath.Join(opts.OutputDir, "extra.h")
	opts.OnlyBanks = map[byte]struct{}{0: {}}
	if _, err := Run(opts); err == nil || !strings.Contains(err.Error(), "--clock-header") {
		t.Fatalf("partial run: %v", err)
	}
}

func TestClockHeaderLookup(t *testing.T) {
	rows := []clockBlock{
		{clockKey: clockKey{0, 0}, End: 1, Base: 14, Ops: 1, Stop: true},
		{clockKey: clockKey{0x7e00f1, 2}, End: 0x7e00f3, Base: 16, Ops: 1, Stop: true},
		{clockKey: clockKey{0x7e00fc, 0}, End: 0x7e00fd, Base: 14, Ops: 1},
		{clockKey: clockKey{0x7e00ff, 3}, End: 0x7e0101, ExitMX: 0, Base: 22, Ops: 1},
		{clockKey: clockKey{0x7e0101, 0}, End: 0x7e0107, Base: 82, DirectPage: 6, IORebate: 4, Ops: 3, Stop: true, Taken: 6},
		{clockKey: clockKey{0x7e0101, 3}, End: 0x7e0103, Base: 24, Ops: 1, ExitMX: 2},
		{clockKey: clockKey{0x7e0103, 0}, End: 0x7e0104, Base: 14, Ops: 1, Stop: true},
		{clockKey: clockKey{0x7effff, 0}, End: 0x7f0000, Base: 14, Ops: 1},
		{clockKey: clockKey{0x7f0000, 0}, End: 0x7f0001, Base: 14, Ops: 1, Stop: true},
		{clockKey: clockKey{0xffffff, 0}, End: 0x1000000, Base: 14, Ops: 1},
	}
	h, err := clockHeader("fixture", rows)
	if err != nil {
		t.Fatal(err)
	}
	checkClockC(t, h, `
    /* Even a key with all zero address and mode fields starts invalid.
     * Force every access into one slot and vary one key field at a time. */
    check(0,0,0,0,0x40,14,1);
    check(0x7e00f1,0,2,0,0x40,16,1);
    check(0x7e0101,0x7e0103,0,0,0x40,88,3);
    check(0x7e0101,0x7e0103,3,0,0x40,24,1);
    check(0x7e0101,0x7e0103,0,0,0x40,88,3);
    check(0x7e0101,0x7e0107,0,0,0x40,82,3);
    check(0x7e0101,0x7e0107,0,7,0x40,88,3);
    check(0x7e0101,0x7e0107,0,7,0x80,84,3);
    uint32_t prior = cache[0].key;
    check(0x7e0101,0x7e0107,0,1,0x3f,84,3);
    assert(prior == cache[0].key);
    check(0x7e0101,0x17e0107,0,1,0x3f,90,3);
    assert(cache[0].next == 0x17e0107u);
    assert(sr_clock_estimate_cached(cache,3,0,0,0,0,0,&cost,&ops));
    assert(sr_clock_estimate_cached(cache,0,0,0,0,0,0,&cost,&ops));
    assert(sr_clock_estimate_cached(0,128,0,0,0,0,0,&cost,&ops));
    assert(cache[0].next == 0x17e0107u);
    check(0x7e00ff,0x7e0101,3,0,0,22,1);
    check(0x7e00ff,0x7e0107,3,0,0x40,104,4);
    check(0x7e00ff,0x7e0101+8,3,1,0xbf,112,4);
    check(0x7e0101,0x7e0107,0,1,0xc0,88,3);
    check(0x7effff,0,0,0,0,14,1);
    check(0xffffff,0,0,0,0,14,1);
    check(0,0,0,0,0,14,1);
    prior = cache[0].key;
    miss(0x1000000,0);
    miss(0x7d00ff,3);
    miss(0x7e02ff,3);
    miss(0x7e00fe,3);
    miss(0x7e00ff,2);
    miss(0x7e00ff,4);
    miss(0x7e00fc,0); /* continuation PC missing */
    miss(0x7e0101,3); /* continuation M/X missing */
    assert(cache[0].key == prior && !cache[0].next);
`)
	// A full bank of NOPs exceeds the small descriptor's length, clock
	// and operation fields. It must neither wrap nor enter the next bank.
	h, err = clockHeader("wide", []clockBlock{{clockKey: clockKey{0xff0000, 1}, End: 0x1000000, Ops: 65536, Base: 14 * 65536}})
	if err != nil {
		t.Fatal(err)
	}
	checkClockC(t, h, "check(0xff0000,0,1,0,0,917504,65536);")
	for _, invalid := range [][]clockBlock{nil, {rows[0], rows[0]}, {rows[2], rows[1]}, {{clockKey: clockKey{0xffffff, 0}, End: 0x1000001, Base: 16, Ops: 1}}} {
		if _, err := clockHeader("invalid", invalid); err == nil {
			t.Fatal("invalid timing accepted", invalid)
		}
	}
}

func checkClockC(t *testing.T, header, code string) {
	t.Helper()
	compileClockC(t, header, code)
	compileClockC(t, "#define SR_CLOCK_DIRECT_COSTS 1\n"+header, code)
}

func compileClockC(t *testing.T, header, code string) {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	dir := t.TempDir()
	src := `#include <assert.h>
#include "clocks.h"
#include "clocks.h"
#define check(p,n,m,d,b,c,o) do { \
    assert(sr_clock_estimate(p,n,m,d,b,&cost,&ops)); \
    assert(cost == (c) && ops == (o)); \
    for (int attempt = 0; attempt < 2; ++attempt) { \
        cost = ops = 0; \
        assert(sr_clock_estimate_cached(cache,1,p,n,m,d,b,&cost,&ops)); \
        assert(cost == (c) && ops == (o)); \
    } \
} while(0)
#define miss(p,m) do { \
    cost = 31; ops = 19; \
    assert(!sr_clock_estimate(p,0,m,0,0,&cost,&ops)); \
    assert(!sr_clock_estimate_cached(cache,1,p,0,m,0,0,&cost,&ops)); \
    assert(cost == 31 && ops == 19); \
} while(0)
int main(void) {
    uint32_t cost, ops;
    struct sr_clock_cache_entry cache[1] = {{0}};
` + code + "\nreturn 0;\n}\n"
	for file, body := range map[string]string{"clocks.h": header, "check.c": src} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(dir, "check")
	if out, err := exec.Command(cc, "-std=c11", "-pedantic", "-Wall", "-Wextra", "-Werror", "-O2", filepath.Join(dir, "check.c"), "-o", bin).CombinedOutput(); err != nil {
		t.Fatalf("compiling header: %v\n%s", err, out)
	}
	if out, err := exec.Command(bin).CombinedOutput(); err != nil {
		t.Fatalf("clock check: %v\n%s", err, out)
	}
}

// ID zero is reserved. The last packed ID must still carry a full
// conditional step, and the next distinct cost must trigger fallback.
func TestClockCostIndexLimit(t *testing.T) {
	costs := make([]clockCost, 8194)
	for i := 1; i <= 8192; i++ {
		costs[i] = clockCost{base: uint32(1000 + i), length: 510, ops: 255, step: 5}
	}
	costs[8193] = costs[8191]
	costs[8193].step = 0
	if p, ids := packClockCosts(costs); p != nil || ids != nil {
		t.Fatal("packed more than 8191 distinct costs")
	}
	costs[8192] = costs[8193]
	p, ids := packClockCosts(costs)
	if len(p) != 8192 || len(ids) != len(costs) || ids[0] != 0 ||
		ids[8191] != 5<<13|8191 || ids[8192] != 8191 || ids[8193] != 8191 {
		t.Fatal("overflow or lost step on last valid ID")
	}
}

func TestClockCostOperandLimit(t *testing.T) {
	for _, operands := range []uint32{255, 256} {
		end := 0x700 + 255 + operands
		rows := []clockBlock{
			{clockKey: clockKey{0x700, 0}, End: end, Base: 5000, Ops: 255, ExitMX: 2},
			{clockKey: clockKey{end, 2}, End: end + 1, Base: 14, Ops: 1, Stop: true},
		}
		h, err := clockHeader("operand limit", rows)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(h, "#define SR_CLOCK_PACKED_COSTS 1") != (operands == 255) {
			t.Fatalf("wrong format for %d operand bytes", operands)
		}
		checkClockC(t, h, fmt.Sprintf("check(0x700,%d,0,0,0,5000,255); check(0x700,0,0,0,0,5014,256);", end))
	}
}
