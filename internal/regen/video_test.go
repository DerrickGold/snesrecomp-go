package regen

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestCompactVideoPasses(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("compact-code.json", []byte(`"shipping"`))
	put("compact-hot-pcs.txt", []byte("008040\n008042\n008047\n"))
	put("bank00.cfg", []byte("bank = 00\nfunc Cold 8000 entry_mx:1,1\nfunc Hot 8040 entry_mx:1,1\n"))
	rom := make([]byte, 0x8000)
	for _, offset := range []int{0, 64} {
		// BIT $4212 / BEQ. An unrelated prefix before the writes must
		// not pull them into an earlier packed run or macro.
		code := []byte{0xa9, 0x40, 0x2c, 0x12, 0x42, 0xf0, 0xfb, 0xe8, 0x86, 0x1f, 0xc8}
		for i := byte(0); i < 4; i++ {
			code = append(code, 0xb5, 0x20+i, 0x8d, 0x0d+i/2, 0x21)
		}
		copy(rom[offset:], append(code, 0x60))
	}
	put("data.sfc", rom)
	generate := func(passes string, jobs int) []byte {
		t.Helper()
		opt := Options{ROMPath: filepath.Join(dir, "data.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"),
			CompactCode: true, ExperimentalSemanticIR: passes, ExperimentalPackedFlow: true, AllowStubs: true, Jobs: jobs}
		if _, err := Run(opt); err != nil {
			t.Fatal(err)
		}
		var out []byte
		for _, file := range []string{"compact_v2.h", "compact_v2.c", "bank00_v2.c"} {
			data, err := os.ReadFile(filepath.Join(opt.OutputDir, file))
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, data...)
		}
		return out
	}
	for _, passes := range []string{"", "beam-polls", "ppu-writes", "fusion,beam-polls,ppu-writes"} {
		got := generate(passes, 1)
		if passes == "fusion,beam-polls,ppu-writes" && !bytes.Equal(got, generate(passes, 3)) {
			t.Fatal("worker-dependent compact output")
		}
		beam := passes == "beam-polls" || passes == "fusion,beam-polls,ppu-writes"
		ppu := passes == "ppu-writes" || passes == "fusion,beam-polls,ppu-writes"
		for marker, want := range map[string]bool{
			"SNESRECOMP_SEMANTIC_BEAM_POLLS 2": beam, "cpu_poll_beam(cpu);": beam,
			"SNESRECOMP_SEMANTIC_PPU_WRITES 2": ppu, "if (!sr_compact_ppu_writes_": ppu,
			"int sr_compact_ppu_writes_": ppu, "return sr_try_ppu_writes(cpu,": ppu,
		} {
			if bytes.Contains(got, []byte(marker)) != want {
				t.Errorf("%q: expected %q present=%t", passes, marker, want)
			}
		}
	}
}
