package codegen

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestCompactHandlerOrderUsesOnlyReachableRuns(t *testing.T) {
	keys := make([]string, 66)
	for i := range keys {
		keys[i] = fmt.Sprintf("%02d", i)
	}
	chain := func(indices ...int) compactRun {
		var run compactRun
		for _, i := range indices {
			run.ops = append(run.ops, CompactRunOp{key: keys[i]})
		}
		return run
	}
	runs := map[string]compactRun{
		"one":    chain(0, 3, 0, 3, 2, 3, 4, 3, 64, 3, 64, 3, 64),
		"two":    chain(1, 1, 1, 1),
		"unused": chain(0, 1, 0, 1, 0, 1, 0),
	}
	want := slices.Clone(keys)
	// The tie between 2 and 4 is resolved by original rank. The stronger
	// edge into the next frequency band cannot pull 64 into this band.
	want[1], want[3] = want[3], want[1]
	for i := 0; i < 8; i++ {
		got := compactHandlerOrder(keys, []string{"one", "two"}, runs)
		if !slices.Equal(got, want) {
			t.Fatalf("order %v, want %v", got, want)
		}
	}
	if keys[1] != "01" {
		t.Fatal("changed serialized ID order")
	}
}

func TestCompactPoolLayoutPreservesSuffixOwners(t *testing.T) {
	a, b, c := uint32(10), uint32(100), uint32(30)
	records := map[string]string{"a": "abcd\x00", "alias": "abcd\x00", "suffix": "cd\x00", "other": "pqcd\x00", "bare": "\xff\x01\x00"}
	runs := map[string]compactRun{"a": {pc: &b}, "alias": {pc: &b}, "suffix": {pc: &a}, "other": {pc: &c}, "bare": {}}
	data, offsets := poolCompactRuns(records)
	old := offsets[records["suffix"]] - offsets[records["a"]]
	if old != 2 {
		t.Fatalf("expected shared suffix, got %d", old)
	}
	runs["suffix"] = compactRun{}
	data = compactPoolByPC(records, runs, data, offsets, 0)
	if string(data) != "pqcd\x00abcd\x00\xff\x01\x00" {
		t.Fatalf("%q", data)
	}
	for _, v := range records {
		i := offsets[v]
		if string(data[i:i+len(v)]) != v {
			t.Fatalf("lost %q at %d", v, i)
		}
	}
	if offsets[records["suffix"]]-offsets[records["a"]] != old {
		t.Fatal("suffix reassigned to another root")
	}
	data, offsets = poolCompactRuns(records)
	runs["suffix"] = compactRun{pc: &a}
	data = compactPoolByPC(records, runs, data, offsets, 0)
	if !strings.HasPrefix(string(data), records["a"]) {
		t.Fatal("did not honor earlier suffix PC")
	}
}

func TestPackedHandlerLayoutKeepsEncoding(t *testing.T) {
	c := NewCompactCatalog()
	ops := []CompactRunOp{{key: "a", body: "A();"}, {key: "b", body: "B();"}, {key: "c", body: "C();"}}
	c.CompactRun([]CompactRunOp{ops[0], ops[2], ops[0], ops[2], ops[0]}, nil)
	c.CompactRun([]CompactRunOp{ops[1], ops[1], ops[1]}, nil)
	beforeH, beforeC := c.Sources(nil)
	c.LayoutPackedHandlers = true
	h, body := c.Sources(nil)
	stripped := strings.Replace(h, "#define SNESRECOMP_COMPACT_HANDLER_LAYOUT 1\n", "", 1)
	a, _, found := strings.Cut(beforeC, "        SR_COMPACT_RUN_CASE(")
	b, _, _ := strings.Cut(body, "        SR_COMPACT_RUN_CASE(")
	if !found || a != b || stripped != beforeH || body == beforeC {
		t.Fatal("expected a label permutation only")
	}
	if strings.Index(body, "SR_COMPACT_RUN_CASE(4)") > strings.Index(body, "SR_COMPACT_RUN_CASE(3)") {
		t.Fatal("nonadjacent A and C")
	}
}

func TestPackedPCLineLayout(t *testing.T) {
	records := map[string]string{"a": "ABCDE", "b": "abcd", "c": "XYZ", "d": "123", "suffix": "YZ"}
	runs := map[string]compactRun{}
	for i, name := range []string{"a", "b", "c", "d", "suffix"} {
		pc := uint32(i)
		runs[name] = compactRun{pc: &pc}
	}
	for line, want := range map[int]string{0: "ABCDEabcdXYZ123", 8: "ABCDEXYZabcd123", 16: "ABCDEabcdXYZ123"} {
		data, offsets := poolCompactRuns(records)
		data = compactPoolByPC(records, runs, data, offsets, line)
		if string(data) != want {
			t.Fatalf("line %d got %q want %q", line, data, want)
		}
		for _, record := range records {
			start := offsets[record]
			if string(data[start:start+len(record)]) != record {
				t.Fatalf("changed %q", record)
			}
		}
		if offsets["YZ"] != offsets["XYZ"]+1 {
			t.Fatal("broke a suffix")
		}
	}
}
