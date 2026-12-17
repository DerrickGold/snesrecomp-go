package main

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

// The only user configuration is the ordinary public registry. The two
// callers use the same indexed operation but point at different records.
func TestAutomaticScriptCLI(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	put := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	data := make([]byte, 0x8000)
	copy(data, []byte{0xa2, 0x80, 0x85, 0xfc, 0, 0, 0xa2, 0x84, 0x85, 0xfc, 0, 0, 0x60})
	copy(data[0x580:], []byte{0x10, 0x88, 0, 0, 0x20, 0x88})
	copy(data[0x810:], []byte{0xe6, 0x35, 0x60})
	copy(data[0x820:], []byte{0xe6, 0x36, 0x60})
	copy(data[0x830:], []byte{0xe6, 0x39, 0x60}) // reached only through a public C tail
	rom := put("example.sfc", data)
	put("bank00.cfg", []byte("bank = 00\nfunc Caller 8000 entry_mx:0,0\nfunc Counter 8810 entry_mx:0,0\nfunc Plain 8820 entry_mx:0,0\nfunc Second 8830 entry_mx:0,0\nhle_func_if 8810 Increment Ready source\nhle_func_if 8830 Continue SecondReady source\n"))
	put("compact-code.json", []byte(`"shipping"`))
	run := func(extra ...string) {
		t.Helper()
		args := []string{"--rom", rom, "--cfg-dir", dir, "--out-dir", out, "--allow-stubs", "--compact-code"}
		if err := regenerate(append(args, extra...)); err != nil {
			t.Fatal(err)
		}
	}
	run()
	registry := read("dispatch_v2.c")
	if strings.Contains(read("bank00_v2.c"), "cpu_finish_hle_threaded_return(") {
		t.Fatal("automatic script epilogue leaked into ordinary build")
	}
	run("--experimental-script-calls", "auto", "--jobs", "1")
	h, r := read("script_calls.h"), read("script_calls.json")
	var report struct {
		Selected string `json:"selected_bank"`
		Roots    int    `json:"admitted_roots"`
	}
	if err := json.Unmarshal([]byte(r), &report); err != nil || report.Selected != "00" || report.Roots != 2 {
		t.Fatalf("bad selection %v %s", err, r)
	}
	if !strings.Contains(h, "sr_script_resume_next") || !strings.Contains(h, "h8820_8820:") || strings.Contains(h, "h8810_8810:") || strings.Contains(h, "Ready") || strings.Contains(h, "Increment") || strings.Contains(h, "sr_script_hle") || registry != read("dispatch_v2.c") {
		t.Fatal("inferred or bypassed an opaque hook")
	}
	linked := t.TempDir()
	for _, packed := range []bool{false, true} {
		if packed {
			put("compact-hot-pcs.txt", []byte("008810\n"))
		}
		run("--experimental-script-calls", "auto", "--jobs", "3")
		bank := read("bank00_v2.c")
		if !strings.Contains(bank, "cpu_finish_hle_threaded_return(") {
			t.Fatal("automatic scripts lost their paired return epilogue")
		}
		if strings.Contains(bank, "sr_compact_run_block") != packed || !strings.Contains(bank, "sr_compact_script_call_") || !strings.Contains(read("compact_v2.c"), "sr_try_script_call(cpu, entry_s, jsr)") {
			t.Fatalf("missing generated boundary with packed=%t", packed)
		}
		if read("script_calls.h") != h || read("script_calls.json") != r {
			t.Fatal("choice depends on worker count or packing")
		}
		kind := "native"
		if packed {
			kind = "packed"
		}
		if err := os.CopyFS(filepath.Join(linked, kind), os.DirFS(out)); err != nil {
			t.Fatal(err)
		}
	}
	// Make the same fixture large enough for routed continuations. The
	// extra immutable callers are never executed. The original public C
	// hooks must run identically with the public and the entered prologue.
	extended, err := os.ReadFile(filepath.Join(dir, "bank00.cfg"))
	if err != nil {
		t.Fatal(err)
	}
	extended = append(extended, "func Extra 8200 entry_mx:0,0\n"...)
	more := bytes.Clone(data)
	for i := 0; i < 11; i++ {
		pc := 0x8900 + i*16
		copy(more[0x200+6*i:], []byte{0xa2, byte(2 * i), 0x90, 0xfc, 0, 0})
		copy(more[0x1000+2*i:], []byte{byte(pc), byte(pc >> 8)})
		copy(more[pc-0x8000:], []byte{0xe6, byte(0x40 + i), 0x60})
		extended = fmt.Appendf(extended, "func Extra%d %04X entry_mx:0,0\n", i, pc)
	}
	more[0x200+6*11] = 0x60
	put("bank00.cfg", extended)
	put("example.sfc", more)
	for _, kind := range []string{"entered_packed", "entered_native"} {
		if kind == "entered_native" {
			if err := os.Remove(filepath.Join(dir, "compact-hot-pcs.txt")); err != nil {
				t.Fatal(err)
			}
		}
		run("--experimental-script-calls", "auto")
		header, src := read("script_calls.h"), read("compact_v2.c")
		if !strings.Contains(header, "sr_script_bindings,1u,true}") ||
			!strings.Contains(header, "{Counter_M0X0, Ready, Increment, sr_script_guest_008810, sr_sc_invoke_008810}") ||
			strings.Contains(src, "sr_script_bindings") ||
			strings.Contains(header, "target(\"") || strings.Contains(header, "__arm__") ||
			strings.Contains(read("bank00_v2.c"), "sr_compact_run_block") != (kind == "entered_packed") {
			t.Fatalf("%s missing portable generated binding or wrong lowering", kind)
		}
		if err := os.CopyFS(filepath.Join(linked, kind), os.DirFS(out)); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("linked-hooks", func(t *testing.T) {
		if testing.Short() {
			t.Skip("native conformance")
		}
		cmake, ce := exec.LookPath("cmake")
		ctest, te := exec.LookPath("ctest")
		if ce != nil || te != nil {
			t.Skip("CMake and CTest required")
		}
		runtime, err := filepath.Abs("../../runtime")
		if err != nil {
			t.Fatal(err)
		}
		build := filepath.Join(linked, "build")
		for _, args := range [][]string{
			{cmake, "-S", "testdata/auto_hook", "-B", build, "-DRUNTIME=" + runtime, "-DGEN=" + linked},
			{cmake, "--build", build, "--config", "Release", "-j", "4"},
			{ctest, "--test-dir", build, "-C", "Release", "--output-on-failure"},
		} {
			if b, err := exec.CommandContext(t.Context(), args[0], args[1:]...).CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", args, err, b)
			}
		}
	})
	// With only the ordinary ROM registry, no port-defined C hook or
	// manual script owner should be needed, including for a cold caller.
	// Only the reset vector seeds the ordinary graph. Direct calls make
	// both handlers public without a function list or a dispatch hint.
	data[0x7ffc], data[0x7ffd] = 0, 0x81
	copy(data[0x100:], []byte{0xc2, 0x30, 0x20, 0x10, 0x88, 0x20, 0x20, 0x88, 0x20, 0, 0x80, 0x60})
	put("example.sfc", data)
	put("bank00.cfg", []byte("bank = 00\nauto_vectors\n"))
	for _, hot := range []string{"008810\n", "008000\n"} {
		put("compact-hot-pcs.txt", []byte(hot))
		run("--experimental-script-calls", "auto")
		src := read("compact_v2.c")
		if !strings.Contains(src, `#include "script_calls.h"`) || !strings.Contains(src, "sr_try_script_call(cpu, entry_s, jsr)") || !strings.Contains(read("script_calls.h"), "h8810_8810:") || !strings.Contains(read("script_calls.h"), "h8820_8820:") {
			t.Fatal("hookless program needs an external implementation")
		}
		if cc, err := exec.LookPath("cc"); err == nil {
			flags := strings.Fields("-std=c11 -DSNESRECOMP_COMPACT_SHIPPING=1 -DSNESRECOMP_BLOCK_TRACE_MODE=2 -DSNESRECOMP_FAST_BUS=0 -I../../runtime/include -fsyntax-only")
			if b, err := exec.CommandContext(t.Context(), cc, append(flags, filepath.Join(out, "compact_v2.c"))...).CombinedOutput(); err != nil {
				t.Fatalf("hookless generated code: %v\n%s", err, b)
			}
			// Execute the auto implementation against ordinary CPU state, with
			// no adapter, hook registry or C replacement. Any fallback is a failure.
			harness := put("run.c", []byte(`
#include "script_calls.h"
#include <assert.h>
uint32 g_sr_current_guest_block;
bool sr_script_available(CpuState *cpu, unsigned depth) {return depth==3;}
int sr_script_resume(CpuState *cpu,uint32 t,uint32 s,uint16 e,uint32 j){assert(0);return 0;}
int sr_script_resume_next(CpuState *cpu,uint32 t,uint32 s,uint16 e,uint32 j,uint32 *a,uint32 *b){assert(0);return 0;}
int main(void){
    static _Alignas(2) uint8 low[0x2000];
    CpuState c={0};
    c.ram=low;c.X=0x8580;c.S=0x1ff;
    low[0x35]=0xff;
    assert(sr_try_script_call(&c,0x205,0x8003)==-1);
    assert(low[0x35]==0 && low[0x36]==1 && c.S==0x1ff);
    c.X=0x8584;
    assert(sr_try_script_call(&c,0x205,0x8009)==-1);
    assert(low[0x36]==2 && c.S==0x1ff);
    assert(low[0x1fe]==0x0b && low[0x1ff]==0x80);
}
`))
			binary := filepath.Join(dir, "run")
			runFlags := append(flags[:len(flags)-1:len(flags)-1], "-O2", "-I"+out, harness, "-o", binary)
			if b, err := exec.CommandContext(t.Context(), cc, runFlags...).CombinedOutput(); err != nil {
				t.Fatalf("compile handlers: %v\n%s", err, b)
			}
			if b, err := exec.CommandContext(t.Context(), binary).CombinedOutput(); err != nil {
				t.Fatalf("run handlers: %v\n%s", err, b)
			}
		}
	}
	// A program without eligible calls still gets a linkable decline adapter.
	copy(data, bytes.Repeat([]byte{0x60}, 13))
	put("example.sfc", data)
	run("--experimental-script-calls", "auto")
	if !strings.Contains(read("script_calls.h"), "return -2;") || strings.Contains(read("script_calls.json"), "selected_bank") {
		t.Fatal("expected empty selection")
	}
	run()
	for _, name := range []string{"script_calls.h", "script_calls.json"} {
		if _, err := os.Stat(filepath.Join(out, name)); !os.IsNotExist(err) {
			t.Fatalf("stale generated %s: %v", name, err)
		}
	}
}
