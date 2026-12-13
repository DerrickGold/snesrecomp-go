package regen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWRAMRegionOptions(t *testing.T) {
	for _, test := range []struct {
		opts Options
		want string
	}{
		{Options{ExperimentalNativeSpans: -1}, "--experimental-native-spans"},
		{Options{ExperimentalNativeSpans: 1}, "compact shipping"},
		{Options{ExperimentalNativeSpans: 1, CompactCode: true, ConfigDir: t.TempDir()}, "compact shipping"},
		{Options{ExperimentalSharedContinuations: -1}, "--experimental-shared-continuations"},
		{Options{ExperimentalSharedContinuations: 1}, "compact shipping"},
		{Options{ExperimentalSharedContinuations: 1, CompactCode: true, ConfigDir: t.TempDir()}, "compact shipping"},
		{Options{ExperimentalWRAMRegions: "loops"}, "--experimental-wram-regions"},
		{Options{ExperimentalWRAMRegions: "continuations"}, "--experimental-wram-regions"},
		{Options{ExperimentalWRAMRegions: "continuations", ExperimentalDecisionGraphs: 1}, "compact shipping"},
		{Options{ExperimentalWRAMRegions: "unknown", ExperimentalDecisionGraphs: 1}, "--experimental-wram-regions"},
		{Options{ExperimentalWRAMRegions: "loops", ExperimentalDecisionGraphs: 1}, "compact shipping"},
		{Options{ExperimentalWRAMRegions: "stores", ExperimentalDecisionGraphs: 1, CompactCode: true, ConfigDir: t.TempDir()}, "compact shipping"},
	} {
		if _, err := Run(test.opts); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("accepted invalid WRAM options or failed too late: %v", err)
		}
	}
}

func TestWRAMRegionRegen(t *testing.T) {
	dir := t.TempDir()
	rom := make([]byte, 0x8000)
	// LDA $10,X / STA $20,X / INX / INX / BNE $8000 / RTS.
	copy(rom, []byte{0xb5, 0x10, 0x95, 0x20, 0xe8, 0xe8, 0xd0, 0xf8, 0x60})
	for name, data := range map[string][]byte{
		"loop.sfc":            rom,
		"compact-hot-pcs.txt": []byte("008008\n"), // Keep RTS native and pack the loop body.
		"bank00.cfg":          []byte("bank = 00\nfunc Start 8000 entry_mx:1,1\n"),
		"compact-code.json":   []byte("\"shipping\"\n"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, mode := range []string{"", "stores", "loops", "continuations"} {
		sharedBudget := 0
		if mode == "continuations" {
			sharedBudget = 2
		}
		out := t.TempDir()
		_, err := Run(Options{
			ConfigDir: dir, ROMPath: filepath.Join(dir, "loop.sfc"), OutputDir: out,
			CompactCode: true, ExperimentalTunedIR: true,
			ExperimentalDecisionGraphs: 1, ExperimentalWRAMRegions: mode,
			ExperimentalSharedContinuations: sharedBudget,
			ExperimentalNativeSpans:         sharedBudget,
		})
		if err != nil {
			t.Fatal(err)
		}
		header, err := os.ReadFile(filepath.Join(out, "compact_v2.h"))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(header), "#define SNESRECOMP_COMPACT_SHARED_CONTINUATIONS 2") != (sharedBudget != 0) {
			t.Fatalf("wrong shared path budget for %q", mode)
		}
		if strings.Contains(string(header), "#define SNESRECOMP_COMPACT_NATIVE_SPANS ") != (sharedBudget != 0) {
			t.Fatalf("wrong native span marker for %q", mode)
		}
		const prefix = "SNESRECOMP_COMPACT_WRAM_REGIONS_"
		if strings.Contains(string(header), prefix) != (mode != "") || mode != "" && !strings.Contains(string(header), prefix+strings.ToUpper(mode)+" 1") {
			t.Fatalf("wrong WRAM policy marker for %q", mode)
		}
		names, err := filepath.Glob(filepath.Join(out, "*.c"))
		if err != nil {
			t.Fatal(err)
		}
		var c strings.Builder
		for _, name := range names {
			body, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			c.Write(body)
		}
		if strings.Contains(c.String(), "sr_write_wram8(real,") != (mode != "") || strings.Contains(c.String(), "--remaining") != (mode == "loops" || mode == "continuations") {
			t.Fatalf("wrong native loop for %q", mode)
		}
	}
}
