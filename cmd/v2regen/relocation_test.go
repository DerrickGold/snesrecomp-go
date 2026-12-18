package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSuperFXRelocationCLI(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	data := make([]byte, 0x10000)
	data[0x7fd5], data[0x7fd6], data[0x7fde], data[0x7fdf] = 0x20, 0x13, 0xff, 0xff
	data[0x7ffd], data[0x7fef] = 0x80, 0x01 // reset $8000 and IRQ $0100
	copy(data, []byte{0x22, 0x00, 0x31, 0x7e, 0x60})
	data[0x8000], data[0x8010] = 0x6b, 0x40 // RTL and RTI
	rom := put("test.sfc", data)
	put("bank00.cfg", []byte("bank = 00\nauto_vectors\n"))
	put("bank7e.cfg", []byte("bank = 7e\n"))
	out := filepath.Join(dir, "out")
	args := []string{"regen", "--rom", rom, "--cfg-dir", dir, "--out-dir", out}
	if err := run(args); err == nil || !strings.Contains(err.Error(), "--superfx") {
		t.Fatalf("missing board opt-in: %v", err)
	}
	if err := run(append(args, "--superfx", "--relocate", "01:8000,7e:3100,008", "--relocate", "01:8010,00:0100,0x01")); err != nil {
		t.Fatal(err)
	}
	dispatch, err := os.ReadFile(filepath.Join(out, "dispatch_v2.c"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"I_RESET_M1X1", "I_IRQ_M0X0", "I_IRQ_M1X1", "bank_7E_3100_M1X1"} {
		if !strings.Contains(string(dispatch), name) {
			t.Errorf("missing %s", name)
		}
	}
}

// Keep the copy in ordinary generated code without changing an otherwise
// identical block elsewhere in the cartridge.
func TestNativeRelocatedPacking(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	data := make([]byte, 0x10000)
	data[0x7fd5], data[0x7fd6], data[0x7fde], data[0x7fdf] = 0x20, 0x13, 0xff, 0xff
	code := []byte{0xa9, 0x21, 0x8d, 0x34, 0x12, 0xee, 0x34, 0x12, 0xd0, 0xf6, 0x6b}
	copy(data[0x8000:], code)
	copy(data[0x80:], code)
	rom := put("test.sfc", data)
	put("bank00.cfg", []byte("bank = 00\nfunc Normal 8080 entry_mx:1,0\n"))
	put("bank7e.cfg", []byte("bank = 7e\nfunc Copied 3100 entry_mx:1,0\n"))
	out := filepath.Join(dir, "out")
	base := []string{"regen", "--rom", rom, "--cfg-dir", dir, "--out-dir", out, "--superfx", "--compact-code", "-fpacked-runs"}
	if err := run(append(base, "-fnative-relocated-loops")); err == nil || !strings.Contains(err.Error(), "requires --relocate") {
		t.Fatalf("missing copy contract: %v", err)
	}
	for _, enable := range []bool{false, true} {
		args := append(base, "--relocate", "01:8000,7e:3100,0x0b")
		if enable {
			args = append(args, "-fnative-relocated-loops")
		}
		if err := run(args); err != nil {
			t.Fatal(err)
		}
		for _, bank := range []string{"00", "7e"} {
			code, err := os.ReadFile(filepath.Join(out, "bank"+bank+"_v2.c"))
			if err != nil {
				t.Fatal(err)
			}
			if packed := strings.Contains(string(code), "sr_compact_run_block("); packed != (bank == "00" || !enable) {
				t.Fatalf("enabled %t, bank %s packed=%t\n%s", enable, bank, packed, code)
			}
		}
	}
}
