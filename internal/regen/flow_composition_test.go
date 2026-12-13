package regen

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// A synthetic bank uses nested JSRs, two counted fills and an explicit
// BRA to a private return block. Check the complete two-pass pipeline.
func TestSemanticCompositionPipeline(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("compact-code.json", []byte(`"shipping"`))
	write("compact-hot-pcs.txt", []byte("008040\n008060\n008065\n"))
	write("bank00.cfg", []byte("bank = 00\nfunc Entry 8000 entry_mx:1,1\nfunc Middle 8010 entry_mx:1,1\nfunc End 8020 entry_mx:1,1\nfunc ColdFill 8030 entry_mx:1,1\nfunc HotFill 8040 entry_mx:1,1\nfunc Cold 8050 entry_mx:1,1\nfunc Hot 8060 entry_mx:1,1\n"))
	rom := make([]byte, 0x8000)
	copy(rom, []byte{0x20, 0x10, 0x80, 0x60})
	copy(rom[0x10:], []byte{0x20, 0x20, 0x80, 0xe8, 0x60})
	copy(rom[0x20:], []byte{0xc8, 0x60})
	for _, off := range []int{0x30, 0x40} {
		copy(rom[off:], []byte{0x95, 0x20, 0xca, 0xd0, 0xfb, 0x60})
	}
	for _, off := range []int{0x50, 0x60} {
		copy(rom[off:], []byte{0xb5, 0x20, 0x80, 0x01, 0xea, 0xb5, 0x30, 0x60})
	}
	write("data.sfc", rom)
	opt := Options{ROMPath: filepath.Join(dir, "data.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"), CompactCode: true, ExperimentalDirectRoutes: true, AllowStubs: true, Jobs: 1}
	emit := func(mode string) []byte {
		t.Helper()
		opt.ExperimentalSemanticIR = mode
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
	before := emit("")
	both := emit("nested,loops,chains")
	for _, marker := range []string{"SEMANTIC_NESTED 1", "SEMANTIC_FILL 2", "SEMANTIC_LOOP_NATIVE 1", "SEMANTIC_LOOP_PACKABLE 1", "SEMANTIC_CHAIN_PACKED 1", "SEMANTIC_CHAIN_NATIVE 1", "memset(real->ram"} {
		if !bytes.Contains(both, []byte(marker)) || bytes.Contains(before, []byte(marker)) {
			t.Errorf("missing or leaked %s", marker)
		}
	}
	opt.Jobs = 3
	if !bytes.Equal(both, emit("chains,loops,nested")) || !bytes.Equal(before, emit("")) {
		t.Fatal("pass ordering or worker count changed output")
	}
}
