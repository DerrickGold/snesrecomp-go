package regen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/script"
)

func TestAutomaticScriptScopesFinalCallSites(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("compact-code.json", []byte(`"shipping"`))
	write("bank00.cfg", []byte("bank = 00\nfunc CallerA 8000 entry_mx:0,0\nfunc IncA 8810 entry_mx:0,0\n"))
	write("bank01.cfg", []byte("bank = 01\nfunc CallerB 8000 entry_mx:0,0\nfunc IncB 8810 entry_mx:0,0\n"))
	// Both banks have an eligible call at the same low PC. Only bank 01
	// also has the second call, so the whole-program selector prefers it.
	image := make([]byte, 0x10000)
	for _, base := range []int{0, 0x8000} {
		copy(image[base:], []byte{0xa2, 0x80, 0x85, 0xfc, 0, 0, 0x60})
		copy(image[base+0x810:], []byte{0xe6, 0x35, 0x60})
	}
	copy(image[0x8006:], []byte{0xa2, 0x84, 0x85, 0xfc, 0, 0, 0x60})
	o := Options{ConfigDir: dir, OutputDir: filepath.Join(dir, "out"), ROMPath: filepath.Join(dir, "input.sfc"),
		CompactCode: true, AllowStubs: true}
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(o.OutputDir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	run := func(mode string) {
		t.Helper()
		o.ExperimentalScriptCalls = mode
		write("input.sfc", image)
		if _, err := Run(o); err != nil {
			t.Fatal(err)
		}
	}
	report := func() discoveryReport {
		t.Helper()
		var d discoveryReport
		if err := json.Unmarshal([]byte(read(scriptCallsReport)), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	var nativeReport string
	for _, packed := range []bool{false, true} {
		o.Jobs = 1
		if packed {
			write("compact-hot-pcs.txt", []byte("008810\n018810\n"))
			o.Jobs, o.ExperimentalPackedFlow, o.ExperimentalSemanticIR = 3, true, "callbacks"
			o.ExperimentalDirectRoutes = true
		}
		image[0x580], image[0x581] = 0x10, 0x88
		copy(image[0x8580:], []byte{0x10, 0x88, 0, 0, 0x10, 0x88})
		run("")
		ordinary, registry := read("bank00_v2.c"), read("dispatch_v2.c")
		run("auto")
		a, b := read("bank00_v2.c"), read("bank01_v2.c")
		d := report()
		if d.Selected != "01" || !slices.Equal(d.Sites, []string{"018003", "018009"}) || len(d.Banks) != 2 ||
			!slices.Equal(d.Banks[0].Sites, []string{"8003"}) || d.Banks[0].Roots == 0 {
			t.Fatalf("wrong bank or scope: %+v", d)
		}
		if a != ordinary || registry != read("dispatch_v2.c") || strings.Contains(a, "sr_compact_script_call_") ||
			strings.Count(b, "sr_compact_script_call_") != 2 || strings.Contains(b, "sr_compact_run_block") != packed {
			t.Fatalf("wrong automatic emission with packed=%v:\n%s\n%s", packed, a, b)
		}
		if !packed {
			nativeReport = read(scriptCallsReport)
		} else if nativeReport != read(scriptCallsReport) {
			t.Fatal("packing or parallelism changed automatic site selection")
		}
		// Keep all indexed instructions but remove usable script records.
		// The report must distinguish candidates from the empty selection.
		clear(image[0x580:0x582])
		clear(image[0x8580:0x8586])
		run("auto")
		d = report()
		if d.Selected != "" || d.Roots != 0 || d.Sites == nil || len(d.Sites) != 0 || len(d.Banks) != 2 ||
			!strings.Contains(read(scriptCallsHeader), "return -2;") {
			t.Fatalf("unexpected decline report: %+v", d)
		}
		for _, name := range []string{"bank00_v2.c", "bank01_v2.c", codegen.CompactSource, codegen.CompactHeader} {
			if strings.Contains(read(name), "sr_compact_script_call_") {
				t.Fatalf("declined automatic plan retained a script call in %s", name)
			}
		}
	}
}

func TestAutomaticScriptBindsFinalRegistry(t *testing.T) {
	// A later pass may expose an entry or add a missing-width stub
	// before an already discovered target. Preserve its real row number,
	// including intervening banks and narrow-only rows.
	var got map[uint16]uint32
	plan := automaticScriptPlan{bank: 1, render: func(rows map[uint16]uint32) (string, *script.RouteTable) {
		got = rows
		return "adapter", nil
	}}
	rows := []codegen.DispatchRow{
		{Address: 0x008810, Slots: [4]string{"other"}},
		{Address: 0x018800, Slots: [4]string{"", "narrow"}},
		{Address: 0x018810, Slots: [4]string{"wide"}},
		{Address: 0x028810, Slots: [4]string{"alias"}},
	}
	if plan.header(rows) != "adapter" || len(got) != 1 || got[0x8810] != 2 {
		t.Fatalf("unexpected initial routes %v", got)
	}
	earlier := got
	rows = slices.Insert(rows, 1, codegen.DispatchRow{Address: 0x018001, Slots: [4]string{"late"}})
	if plan.header(rows) != "adapter" || len(got) != 2 || got[0x8810] != 3 || got[0x8001] != 1 || earlier[0x8810] != 2 {
		t.Fatalf("retained pre-emission routes %v / %v", earlier, got)
	}
}
