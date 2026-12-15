package regen

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestProofPipeline(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, v []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), v, 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("compact-code.json", []byte(`"shipping"`))
	put("bank00.cfg", []byte("bank = 00\nfunc Cold 8000 entry_mx:1,1\nfunc Hot 8020 entry_mx:1,1\nfunc Fill 8040 entry_mx:1,1\nfunc Copy 8060 entry_mx:1,1\n"))
	put("compact-hot-pcs.txt", []byte("008020\n008023\n008026\n"))
	rom := make([]byte, 0x8000)
	for _, idx := range []int{0, 0x20} {
		copy(rom[idx:], []byte{0x20, 0x40, 0x80, 0x20, 0x60, 0x80, 0x60})
	}
	// LDX #0 / STA $0700,X / INX / CPX #16 / BNE / RTS
	copy(rom[0x40:], []byte{0xa2, 0, 0x9d, 0, 7, 0xe8, 0xe0, 16, 0xd0, 0xf8, 0x60})
	// LDA $1000,X / CMP #$ff / BEQ done / STA $1200,Y / INX / INY / BRA / RTS
	copy(rom[0x60:], []byte{0xbd, 0, 0x10, 0xc9, 0xff, 0xf0, 7, 0x99, 0, 0x12, 0xe8, 0xc8, 0x80, 0xf2, 0x60})
	put("data.sfc", rom)
	emit := func(mode string, jobs int) []byte {
		t.Helper()
		o := Options{ROMPath: filepath.Join(dir, "data.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"), CompactCode: true, ExperimentalDirectRoutes: true, ExperimentalSemanticIR: mode, AllowStubs: true, Jobs: jobs}
		if _, err := Run(o); err != nil {
			t.Fatal(err)
		}
		var buf []byte
		for _, name := range []string{"compact_v2.h", "compact_v2.c", "bank00_v2.c"} {
			b, err := os.ReadFile(filepath.Join(o.OutputDir, name))
			if err != nil {
				t.Fatal(err)
			}
			buf = append(buf, b...)
		}
		return buf
	}
	before := emit("nested", 1)
	after := emit("proofs", 1)
	if !bytes.Equal(after, emit("proofs", 3)) || !bytes.Equal(before, emit("nested", 3)) {
		t.Fatal("worker-dependent output or leaked settings")
	}
	for _, marker := range []string{"SEMANTIC_PROOF_COPY 2", "SEMANTIC_PROOF_REPEAT 2", "sr_checked_terminated_copy(", "reps=16u", "sr_checked_leaf_frame("} {
		if !bytes.Contains(after, []byte(marker)) || bytes.Contains(before, []byte(marker)) {
			t.Errorf("missing or leaked %q: %.730s", marker, after)
		}
	}
	exits := emit("share-call-exits", 1)
	if !bytes.Equal(exits, emit("share-call-exits", 3)) || !bytes.Contains(exits, []byte("return sr_compact_propagate(_k);")) || bytes.Contains(exits, []byte("sr_shared_leaf_frame(")) {
		t.Fatal("exceptional exits require neither call specialization nor a particular worker count")
	}
	shared := emit("shared-calls", 1)
	if !bytes.Equal(shared, emit("shared-calls", 3)) || !bytes.Equal(after, emit("proofs", 3)) {
		t.Fatal("shared calls leaked or varied by worker count")
	}
	for _, marker := range []string{"SEMANTIC_PROOF_COPY 2", "SEMANTIC_PROOF_REPEAT 2", "sr_shared_leaf_frame(", "return sr_compact_propagate(_k);"} {
		if !bytes.Contains(shared, []byte(marker)) {
			t.Errorf("shared pipeline missing %s", marker)
		}
	}
}
