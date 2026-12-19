package regen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The same bank can be reached through JML. Its target has two valid M1
// decodes. Speculative M0 decodes encounter a BRK inside the second LDA.
// Pruning removes those M0 symbols, so the JML must not reference them.
func TestLongJumpAfterWidthPruning(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	data := make([]byte, 0x8000)
	copy(data, []byte{0x5c, 0x20, 0x80, 0x00})                    // JML $00:8020
	copy(data[0x20:], []byte{0xa9, 0x17, 0xa9, 0x00, 0x6b, 0x6b}) // LDA #$17 / LDA #$00 / RTL, second RTL bounds BRK scan
	romPath := put("test.sfc", data)
	put("bank00.cfg", []byte("bank = 00\nfunc Jump 8000 entry_mx:0,0\nfunc Jump 8000 entry_mx:1,1\n"))
	for _, mode := range []string{"normal", "compact"} {
		out := filepath.Join(dir, mode)
		if _, err := Run(Options{ROMPath: romPath, ConfigDir: dir, OutputDir: out, Jobs: 1, CompactCode: mode == "compact"}); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(out, "bank00_v2.c"))
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if strings.Contains(s, "bank_00_8020_M0X") || !strings.Contains(s, ", bank_00_8020_M1X1); }") || !strings.Contains(s, "0x008020u") || !strings.Contains(s, "0x008000u") {
			t.Fatalf("%s: JML did not respect variant pruning:\n%s", mode, s)
		}
	}
}
