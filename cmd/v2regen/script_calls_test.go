package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScriptCallsCLI(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, body []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	data := make([]byte, 0x8000)
	// A wide indexed call to a one-instruction counter with a ROM head.
	copy(data, []byte{0xa5, 0x11, 0x85, 0x13, 0xa2, 0x80, 0x85, 0xfc, 0, 0, 0x60})
	copy(data[0x580:], []byte{0x10, 0x88})
	copy(data[0x810:], []byte{0xe6, 0x35, 0x60})
	rom := put("example.sfc", data)
	put("bank00.cfg", []byte("bank = 00\nfunc Caller 8000 entry_mx:0,0\nfunc Counter 8810 entry_mx:0,0\nhle_func_if 8810 Increment Ready source\n"))
	put("compact-code.json", []byte(`"shipping"`))
	const contract = "bank 00\nsites 8007\nheads 8810\n"
	path := put("calls.txt", []byte(contract+"transparent Increment\n"))
	out := filepath.Join(dir, "out")
	args := []string{"--rom", rom, "--cfg-dir", dir, "--out-dir", out, "--allow-stubs", "--compact-code"}
	run := func(extra ...string) {
		t.Helper()
		if err := regenerate(append(args, extra...)); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	run()
	baseline := read("dispatch_v2.c")
	checkSelection := func(packed bool) {
		t.Helper()
		bank := read("bank00_v2.c")
		if bytes.Contains(bank, []byte("sr_compact_run_block")) != packed {
			t.Fatalf("expected packed caller=%t", packed)
		}
		if !bytes.Contains(bank, []byte("sr_compact_script_call_")) ||
			!bytes.Contains(read("compact_v2.h"), []byte("sr_compact_script_call_")) ||
			!bytes.Contains(read("compact_v2.c"), []byte("sr_try_script_call(cpu, entry_s, jsr)")) {
			t.Fatal("configured site or compact helper was dropped")
		}
	}
	run("--experimental-script-calls", path, "--jobs", "1")
	checkSelection(false)
	header := read("script_calls.h")
	if !bytes.Contains(header, []byte("sr_try_script_call")) || !bytes.Equal(read("dispatch_v2.c"), baseline) {
		t.Fatal("missing script helper or altered public registry")
	}
	run("--experimental-script-calls", path, "--jobs", "3")
	if !bytes.Equal(header, read("script_calls.h")) {
		t.Fatal("worker-dependent script header")
	}
	// Keep the caller cold. Its indexed JSR still uses the selector at the
	// boundary of the packed run without enabling the callback analysis.
	put("compact-hot-pcs.txt", []byte("008810\n"))
	run("--experimental-script-calls", path)
	checkSelection(true)
	put("calls.txt", []byte(contract))
	if err := regenerate(append(args, "--experimental-script-calls", path)); err == nil || !strings.Contains(err.Error(), "no admitted script roots") {
		t.Fatalf("bypassed an unapproved conditional hook: %v", err)
	}
	run()
	if bytes.Contains(read("compact_v2.c"), []byte("sr_try_script_call")) ||
		bytes.Contains(read("bank00_v2.c"), []byte("sr_compact_script_call_")) {
		t.Fatal("stale script dependency in ordinary output")
	}
	if _, err := os.Stat(filepath.Join(out, "script_calls.h")); !os.IsNotExist(err) {
		t.Fatalf("stale generated script header: %v", err)
	}
}
