package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Filtering after IR construction leaves stale entry barriers and can make
// otherwise eligible script handlers opaque. Compare the entire generated
// program with generation from the same roots and no hook declarations.
func TestNoHLEHooks(t *testing.T) {
	const roots = "bank = 00\nfunc Caller 8000 entry_mx:0,0\nfunc Counter 8810 entry_mx:0,0\nfunc Plain 8820 entry_mx:0,0\nfunc Extra 8830 entry_mx:0,0\nfunc Family 8840 entry_mx:0,0\n"
	const hooks = "hle_func_if 8810 Replace Ready source\nhle_func_if 8820 Other Check\nhle_func_if 8830 Suffix Accept source entry=standalone\nhle_func_if 8840 Fast Enable source family=counter\n"
	data := make([]byte, 0x8000)
	copy(data, []byte{0xa2, 0x80, 0x85, 0xfc, 0, 0, 0xa2, 0x84, 0x85, 0xfc, 0, 0, 0x60})
	copy(data[0x580:], []byte{0x10, 0x88, 0, 0, 0x20, 0x88})
	for i := 1; i <= 4; i++ {
		copy(data[0x800+16*i:], []byte{0xe6, byte(0x34 + i), 0x60})
	}
	for _, mode := range []string{"ordinary", "native-auto", "packed-auto"} {
		t.Run(mode, func(t *testing.T) {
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
			args := []string{"--allow-stubs", "--rom", put("input.sfc", data), "--cfg-dir", dir, "--out-dir", out, "--optimization-manifest", filepath.Join(out, "manifest.json")}
			files := []string{"bank00_v2.c", "dispatch_v2.c"}
			if mode != "ordinary" {
				put("compact-code.json", []byte("\"shipping\""))
				args = append(args, "--compact-code", "--experimental-script-calls", "auto")
				files = append(files, "compact_v2.c", "compact_v2.h", "script_calls.h", "script_calls.json")
			}
			if mode == "packed-auto" {
				put("compact-hot-pcs.txt", []byte("008810\n"))
			}
			run := func(off bool) {
				t.Helper()
				call := args
				if off {
					call = append(call, "--no-hle-hooks")
				}
				if err := regenerate(call); err != nil {
					t.Fatal(err)
				}
				var manifest struct {
					Settings map[string]any `json:"other_settings"`
				}
				if err := json.Unmarshal([]byte(read("manifest.json")), &manifest); err != nil {
					t.Fatal(err)
				}
				if (manifest.Settings["no-hle-hooks"] == true) != off {
					t.Fatal("manifest disagrees with hook policy")
				}
			}
			cfg := put("bank00.cfg", []byte(roots))
			run(false)
			want := map[string]string{}
			for _, name := range files {
				want[name] = read(name)
			}
			put("bank00.cfg", []byte(roots+hooks))
			run(false)
			withHooks := read("bank00_v2.c")
			if !strings.Contains(withHooks, "Ready(") || !strings.Contains(withHooks, "Suffix(") || !strings.Contains(withHooks, "SNESRECOMP_NATIVE_FAMILY_COUNTER") {
				t.Fatal("control lacks hooks")
			}
			run(true)
			for _, name := range files {
				if read(name) != want[name] {
					t.Errorf("hook-free %s differs from a plain config", name)
				}
			}
			if _, err := os.Stat(filepath.Join(out, "native_families.json")); !os.IsNotExist(err) {
				t.Fatal("stale native family metadata")
			}
			if current, err := os.ReadFile(cfg); err != nil || string(current) != roots+hooks {
				t.Fatal("authored configuration changed")
			}
			if mode != "ordinary" {
				if !strings.Contains(read("script_calls.h"), "h8810_8810:") || !strings.Contains(read("script_calls.h"), "h8820_8820:") {
					t.Fatal("automatic discovery retained stale HLE boundaries")
				}
				if strings.Contains(read("bank00_v2.c"), "sr_compact_run_block") != (mode == "packed-auto") {
					t.Fatal("unexpected lowering")
				}
			}
			run(false)
			if read("bank00_v2.c") != withHooks {
				t.Fatal("ordinary regeneration failed to restore conditional hooks")
			}
		})
	}
}

func TestNoHLEHooksRejectsMixedInputs(t *testing.T) {
	for _, tc := range []struct {
		name, directive, want string
		args                  []string
	}{
		{"function", "hle_func 8000 Replace", "hle_func", nil},
		{"dispatch", "hle_dispatch 8000 Replacement", "hle_dispatch", nil},
		{"upload", "hle_spc_upload 8000 short", "hle_spc_upload", nil},
		{"cop", "cop_dispatch Resume", "cop_dispatch", nil},
		{"standalone without root", "hle_func_if 8810 Suffix Accept source entry=standalone", "exactly one explicit func", nil},
		{"partial", "", "full regeneration", []string{"--banks", "00"}},
		{"script contract", "", "explicit script contract", []string{"--experimental-script-calls", "absent.cfg"}},
		{"shadow analysis", "", "analysis", []string{"--experimental-proven-analysis"}},
		{"database", "", "analysis", []string{"--analysis-db", "absent.json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			rom, out := filepath.Join(dir, "example.sfc"), filepath.Join(dir, "out")
			if err := os.WriteFile(rom, make([]byte, 0x8000), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "bank00.cfg"), []byte("bank = 00\nfunc Caller 8000 entry_mx:0,0\n"+tc.directive+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			args := []string{"--rom", rom, "--cfg-dir", dir, "--out-dir", out, "--allow-stubs", "--no-hle-hooks"}
			if err := regenerate(append(args, tc.args...)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %s rejection, got %v", tc.want, err)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatal("unsafe audit wrote output")
			}
		})
	}
}
