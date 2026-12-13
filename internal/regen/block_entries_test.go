package regen

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestBlockEntryPipeline(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("compact-code.json", []byte(`"shipping"`))
	put("compact-hot-pcs.txt", []byte("008020\n008025\n"))
	put("bank00.cfg", []byte("bank = 00\nfunc Cold 8000 entry_mx:1,1\nfunc Hot 8020 entry_mx:1,1\n"))
	rom := make([]byte, 0x8000)
	for _, off := range []int{0, 0x20} {
		// INX, INY, BRA next, padding, STA $2100, RTS
		copy(rom[off:], []byte{0xe8, 0xc8, 0x80, 1, 0xea, 0x8d, 0, 0x21, 0x60})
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
	for _, passes := range []string{"entries", "entries,chains,loops,nested"} {
		after := emit(passes, 1)
		if !bytes.Equal(after, emit(passes, 3)) {
			t.Fatal("worker dependent output")
		}
		for _, marker := range []string{"SEMANTIC_ENTRY_NATIVE 1", "SEMANTIC_ENTRY_RUN 1"} {
			if bytes.Contains(before, []byte(marker)) || !bytes.Contains(after, []byte(marker)) {
				t.Errorf("%s missing or leaked %s", passes, marker)
			}
		}
		for _, marker := range []string{"0x008005", "0x008025"} {
			if !bytes.Contains(before, []byte(marker)) {
				t.Fatalf("baseline lacks bus marker %s", marker)
			}
		}
		if !bytes.Contains(after, []byte("cpu_trace_block(cpu, 0x008025);")) {
			t.Fatal("native bus marker lost")
		}
		if passes == "entries" {
			if !bytes.Contains(after, []byte("0x008005")) {
				t.Fatal("packed bus marker lost")
			}
		} else {
			// A joined run moves the only bus anchor into a constant
			// handler operand. Verify its exact PC, not just the count.
			if !bytes.Contains(after, []byte("SEMANTIC_CHAIN_PACKED 1")) || !bytes.Contains(after, []byte("uint32 _operand0 = 32773u;\n            sr_compact_run_enter_block(cpu, _operand0);")) {
				t.Fatal("joined bus marker lost")
			}
		}
	}
}
