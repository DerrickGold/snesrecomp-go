package regen

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPackedLocalityRegen(t *testing.T) {
	for _, opt := range []Options{{ExperimentalPackedFlow: true}, {ExperimentalPackedFamilies: true}, {ExperimentalPackedLiterals: true},
		{ExperimentalPackedTickets: true}, {ExperimentalPackedNarrow: true},
		{ExperimentalPackedLineBytes: 32}, {ExperimentalPackedLineBytes: 12}, {ExperimentalPackedLineBytes: -1}} {
		if _, err := Run(opt); err == nil || !strings.Contains(err.Error(), "--experimental-packed-") {
			t.Fatalf("missing shipping prerequisite: %v", err)
		}
	}
	dir := t.TempDir()
	rom := make([]byte, 0x8000)
	// The conditional branch skips a self-contained straight-line block.
	config := "bank = 00\n"
	for i := range 5 {
		config += fmt.Sprintf("func Local%d %04X entry_mx:1,1\n", i, 0x8000+0x40*i)
		copy(rom[0x40*i:], []byte{0x85, 0x12, 0xe8, 0xd0, 0x05, 0x85, 0x20, 0x85, 0x11, 0xe8, 0xa5, 0x20, 0xe8, 0x60})
	}
	for name, data := range map[string][]byte{
		"rom.sfc":             rom,
		"compact-hot-pcs.txt": []byte("008020\n"),
		"compact-code.json":   []byte("\"shipping\"\n"),
		"bank00.cfg":          []byte(config),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	build := func(enabled bool, jobs int) string {
		t.Helper()
		out := t.TempDir()
		options := Options{ROMPath: filepath.Join(dir, "rom.sfc"), ConfigDir: dir, OutputDir: out, CompactCode: true,
			ExperimentalPackedFlow: enabled, ExperimentalPackedFamilies: enabled, ExperimentalPackedLiterals: enabled,
			ExperimentalPackedNarrow: enabled, ExperimentalPackedTickets: enabled, Jobs: jobs}
		if enabled {
			options.ExperimentalPackedLayout = "both"
			options.ExperimentalPackedLineBytes = 32
		}
		_, err := Run(options)
		if err != nil {
			t.Fatal(err)
		}
		var all strings.Builder
		for _, name := range []string{"compact_v2.h", "compact_v2.c", "bank00_v2.c"} {
			buf, err := os.ReadFile(filepath.Join(out, name))
			if err != nil {
				t.Fatal(err)
			}
			all.Write(buf)
		}
		return all.String()
	}
	plain, local := build(false, 1), build(true, 1)
	for _, feature := range []string{"PACKED_LITERALS", "PACKED_FLOW 5", "packed local flow", "PACKED_FAMILIES", "PACKED_NARROW", "PACKED_TICKETS", "PACKED_LINE_BYTES 32"} {
		if strings.Contains(plain, feature) || !strings.Contains(local, feature) {
			t.Errorf("wrong opt-in behavior for %s", feature)
		}
	}
	if local != build(true, 3) {
		t.Fatal("worker-dependent locality plan")
	}
}
