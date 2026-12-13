package codegen

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestCompactRunPoolSharesSitesAndNarrowsOperands(t *testing.T) {
	catalog := NewCompactCatalog()
	makeOp := func(address uint32) CompactRunOp {
		return CompactRunOp{key: "address", body: "cpu->A = _operand0 + _operand1;",
			args: []compactRunArg{{width: 4, value: address}, {width: 2, value: 0}}}
	}
	left, right := uint32(0x8000), uint32(0x8070)
	first := catalog.CompactRun([]CompactRunOp{makeOp(0x12345)}, &left)
	second := catalog.CompactRun([]CompactRunOp{makeOp(0x12345)}, &right)
	third := catalog.CompactRun([]CompactRunOp{makeOp(0x12345)}, nil)
	catalog.CompactRun([]CompactRunOp{makeOp(0x12346)}, nil)
	header, source := catalog.Sources(nil)
	if !strings.Contains(first, "0x008000u") || !strings.Contains(second, "0x008070u") ||
		!strings.Contains(header, "cpu_trace_block((cpu), (pc))") ||
		!strings.Contains(header, "WatchdogCheck();") ||
		!strings.Contains(source, "uint16 _operand1 = 0u;") {
		t.Fatalf("packed entry, watchdog, or zero operand was lost:\n%s\n%s", header, source)
	}
	symbol := regexp.MustCompile(`sr_compact_sequence_[0-9a-f]+`)
	offset := func(call string) int {
		t.Helper()
		expression := regexp.MustCompile(fmt.Sprintf(`#define %s \(sr_compact_run_data \+ (\d+)u\)`, symbol.FindString(call)))
		match := expression.FindStringSubmatch(header)
		if len(match) != 2 {
			t.Fatalf("missing record alias for %s", call)
		}
		value, err := strconv.Atoi(match[1])
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	if offset(first) != 0 || offset(second) != 0 || offset(third) != 0 {
		t.Fatalf("expected two windows onto the same record: %s", header)
	}
	if !strings.Contains(source, "0x02,0x45,0x23,0x01,0x00,") ||
		!strings.Contains(source, "sr_compact_read_operand(code, 3);") {
		t.Fatalf("expected a three-byte address operand: %s", source)
	}
}

func TestPackedRunUniformOperands(t *testing.T) {
	for _, paired := range []bool{false, true} {
		catalog := NewCompactCatalog()
		catalog.PackedRunPairs = paired
		for i := range 32 {
			variable := CompactRunOp{key: "variable", body: "record(_operand0);",
				args: []compactRunArg{{width: 2, value: uint32(i)}}}
			constant := CompactRunOp{key: "constant", body: "record(_operand0);",
				args: []compactRunArg{{width: 4, value: 0xfedcba98}}}
			catalog.CompactRun([]CompactRunOp{variable, constant}, nil)
		}
		_, source := catalog.Sources(nil)
		if !strings.Contains(source, "uint32 _operand0 = 4275878552u;") ||
			!strings.Contains(source, "sr_compact_read_operand(code, 1);") ||
			strings.Contains(source, "sr_compact_read_operand(code, 4);") {
			t.Fatalf("paired=%v: uniform and varying operands were confused", paired)
		}
	}
}

func TestPoolCompactRunsTreatsRecordsAsBytes(t *testing.T) {
	records := map[string]string{"a": "\x01\x82\xff\x00", "b": "\x82\xff\x00", "c": "\xff\x00", "d": "\x01\x82\xff\x00"}
	pool, offsets := poolCompactRuns(records)
	if !bytes.Equal(pool, []byte(records["a"])) || offsets[records["b"]] != 1 || offsets[records["c"]] != 2 {
		t.Fatalf("unexpected record pool %v, offsets %v", pool, offsets)
	}
}

// Exercise both dispatchers and check that sharing block and non-block
// records preserves guest trace, watchdog, and instruction effect order.
func TestPackedRunNativeTraceOrder(t *testing.T) {
	testPackedRunNativeTraceOrder(t, false, false, 0, false, 0)
}

func TestPackedRunOptimizedTraceOrder(t *testing.T) {
	testPackedRunNativeTraceOrder(t, true, false, 0, false, 0)
}

func TestPackedLayoutTraceOrder(t *testing.T) {
	testPackedRunNativeTraceOrder(t, false, true, 0, false, 0)
	testPackedRunNativeTraceOrder(t, true, true, 0, false, 0)
}

func TestPackedTierTraceOrder(t *testing.T) {
	for _, split := range []int{1, 3, 1000} {
		testPackedRunNativeTraceOrder(t, false, true, 102, true, split)
		testPackedRunNativeTraceOrder(t, true, true, 102, true, split)
	}
	for _, count := range []int{1, 102, 253} {
		for _, calls := range []bool{false, true} {
			testPackedRunNativeTraceOrder(t, false, true, count, calls, 0)
			testPackedRunNativeTraceOrder(t, true, true, count, calls, 0)
		}
	}
}

func testPackedRunNativeTraceOrder(t *testing.T, optimized, layout bool, fastCount int, calls bool, split int) {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	catalog := NewCompactCatalog()
	catalog.LayoutPackedRecords = layout
	catalog.LayoutPackedHandlers = layout
	catalog.PackedFastCount = fastCount
	catalog.PackedSecondaryCalls = calls
	catalog.PackedSecondarySplit = split
	catalog.PackedRunPairs = optimized
	catalog.InlinePackedDispatch = optimized
	op := CompactRunOp{key: "record", body: "record(_operand0);", args: []compactRunArg{{width: 4, value: 0x12345}}}
	first, second := uint32(0x008000), uint32(0x129AB0)
	// Keep the real instruction in the extended opcode table. The filler
	// also exercises code generation for a dense single-byte table.
	for i := range 254 {
		entry := CompactRunOp{key: fmt.Sprintf("filler-%03d", i), body: "record(8);"}
		catalog.CompactRun([]CompactRunOp{entry, entry, entry, entry}, nil)
	}
	store := CompactRunOp{key: "store", body: "record(_operand0);", args: []compactRunArg{{width: 1, value: 0x5a}}}
	if optimized {
		// Independent record aliases contain the same two shapes with different
		// immediates. Pair only the shapes, with operands local to each site.
		for i := range 64 {
			distinct := CompactRunOp{key: op.key, body: op.body,
				args: []compactRunArg{{width: 4, value: uint32(0x12000 + i)}}}
			catalog.CompactRun([]CompactRunOp{distinct, store}, nil)
		}
	}
	left := catalog.CompactRun([]CompactRunOp{op, store}, &first)
	right := catalog.CompactRun([]CompactRunOp{op, store}, &second)
	bare := catalog.CompactRun([]CompactRunOp{op, store}, nil)
	header, support := catalog.Sources(nil)
	if strings.Contains(support, "return sr_secondary") != calls || strings.Contains(header, "SNESRECOMP_COMPACT_SECONDARY_CALLS") != calls {
		t.Fatalf("wrong secondary dispatch for count=%d calls=%t", fastCount, calls)
	}
	if strings.Contains(header, "SNESRECOMP_COMPACT_SECONDARY_SPLIT") != (split > 0 && split < 1000) {
		t.Fatalf("unexpected table split for %d", split)
	}
	if fastCount > 0 && !strings.Contains(support, "sr_compact_wide") {
		t.Fatal("expected split dispatcher")
	}
	if optimized && !strings.Contains(support, "record(_operand0);\n            }\n            {") {
		t.Fatal("fixture did not emit a shared pair of adjacent packed instructions")
	}
	dir := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("snesrecomp/game/cpu.h", `#pragma once
#include <stdint.h>
typedef uint8_t uint8;
typedef uint16_t uint16;
typedef uint32_t uint32;
typedef struct { unsigned unused; } CpuState;
`)
	write("snesrecomp/game/trace.h", `#pragma once
#include "cpu.h"
void cpu_trace_block(CpuState *, uint32);
`)
	write("snesrecomp/game/generated_support.h", `#define NOINLINE
void WatchdogCheck(void);
void record(uint32 value);
`)
	write("compact_v2.h", header)
	write("compact_v2.c", support)
	extra := ""
	if fastCount > 0 && !optimized {
		// Every filler has the same count, with keys in lexical order.
		// IDs 104..107 cross both test table boundaries with 102
		// primary handlers. Also exercise escaped -> hot, then a
		// malformed extended ID. The shared cursor must stop there.
		extra = `
    length = 0;
    const uint8 mixed[] = {2, 104, 105, 106, 107, 254, 255, 255, 0, 2, 255, 255, 255, 2, 0};
    sr_compact_run(cpu, mixed);
    assert(length == 8);
    for (unsigned i = 0; i < length; ++i) assert(events[i] == 8);
`
	}
	write("main.c", fmt.Sprintf(`#include <assert.h>
#include "compact_v2.h"
static uint32 events[10];
static unsigned length;
void cpu_trace_block(CpuState *cpu, uint32 pc) { events[length++] = pc; }
void WatchdogCheck(void) { events[length++] = 7; }
void record(uint32 value) { events[length++] = value; }
int main(void) {
    CpuState state = {0};
    CpuState *cpu = &state;
    %s
    %s
    %s
    assert(length == 10);
    assert(events[0] == 0x008000 && events[1] == 7 && events[2] == 0x12345 && events[3] == 0x5a);
    assert(events[4] == 0x129AB0 && events[5] == 7 && events[6] == 0x12345 && events[7] == 0x5a);
    assert(events[8] == 0x12345 && events[9] == 0x5a);
    %s
    return 0;
}
`, left, right, bare, extra))
	run := func(binary string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), binary, args...)
		cmd.Dir = dir
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", binary, err, output)
		}
	}
	run(cc, "-std=c11", "-I.", "compact_v2.c", "main.c", "-o", "packed-test")
	run(filepath.Join(dir, "packed-test"))
	run(cc, "-std=gnu11", "-DSNESRECOMP_COMPACT_THREADED_RUN=1",
		"-I.", "compact_v2.c", "main.c", "-o", "threaded-test")
	run(filepath.Join(dir, "threaded-test"))
}
