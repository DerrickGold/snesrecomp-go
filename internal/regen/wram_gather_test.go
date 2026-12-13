package regen

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestWRAMGatherPipeline(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("compact-code.json", []byte(`"shipping"`))
	put("compact-hot-pcs.txt", []byte("008020\n"))
	put("bank00.cfg", []byte("bank = 00\nfunc Cold 8000 entry_mx:1,1\nfunc Hot 8020 entry_mx:1,1\n"))
	rom := make([]byte, 0x8000)
	for _, off := range []int{0, 0x20} {
		// LDA ($09),Y / STA $0C / LDA ($0C),Y / STA $4000,X / RTS
		copy(rom[off:], []byte{0xb1, 9, 0x85, 12, 0xb1, 12, 0x9d, byte(off), 0x40, 0x60})
	}
	put("data.sfc", rom)
	emit := func(passes string, jobs int) []byte {
		t.Helper()
		opt := Options{ROMPath: filepath.Join(dir, "data.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"), CompactCode: true, ExperimentalDirectRoutes: true, ExperimentalSemanticIR: passes, AllowStubs: true, Jobs: jobs}
		if _, err := Run(opt); err != nil {
			t.Fatal(err)
		}
		var out []byte
		for _, name := range []string{"compact_v2.h", "compact_v2.c", "bank00_v2.c"} {
			data, err := os.ReadFile(filepath.Join(opt.OutputDir, name))
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, data...)
		}
		return out
	}
	before := emit("", 1)
	after := emit("gathers", 1)
	if !bytes.Equal(after, emit("gathers", 3)) {
		t.Fatal("worker dependent output")
	}
	for _, marker := range []string{"SEMANTIC_GATHERS 2", "SNESRECOMP_GATHER_ATTRIBUTES", "NOINLINE int sr_compact_gather_"} {
		if bytes.Contains(before, []byte(marker)) || !bytes.Contains(after, []byte(marker)) {
			t.Errorf("unexpected emission for %q", marker)
		}
	}
	if calls := bytes.Count(after, []byte("if (!sr_compact_gather_")); calls != 2 {
		t.Errorf("wanted hot and packed callers, got %d", calls)
	}
}
