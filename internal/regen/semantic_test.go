package regen

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSemanticShippingPipeline(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("bank00.cfg", []byte("bank = 00\nfunc Entry 8000 entry_mx:1,1\nfunc Leaf 8010 entry_mx:1,1\n"))
	rom := make([]byte, 0x8000)
	// LDA dp, AND immediate, JSR Leaf, RTS. The leaf touches only X.
	copy(rom, []byte{0xa5, 0x12, 0x29, 0x7f, 0x20, 0x10, 0x80, 0x60})
	copy(rom[16:], []byte{0xe8, 0x60})
	write("data.sfc", rom)
	opt := Options{ROMPath: filepath.Join(dir, "data.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"),
		CompactCode: true, ExperimentalSemanticIR: "fusion,summaries,calls,library,forward", AllowStubs: true, Jobs: 1}
	if _, err := Run(opt); err == nil || !strings.Contains(err.Error(), "compact shipping") {
		t.Fatalf("unexpected profile validation: %v", err)
	}
	write("compact-code.json", []byte(`"shipping"`))
	if _, err := Run(opt); err == nil || !strings.Contains(err.Error(), "--experimental-direct-routes") {
		t.Fatalf("missing route validation: %v", err)
	}
	opt.ExperimentalDirectRoutes = true
	emit := func() []byte {
		t.Helper()
		if _, err := Run(opt); err != nil {
			t.Fatal(err)
		}
		h, err := os.ReadFile(filepath.Join(opt.OutputDir, "compact_v2.h"))
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	header := emit()
	for _, expected := range []string{"SEMANTIC_LOAD_LOGIC 1", "SEMANTIC_CALL 1", "SEMANTIC_LEAF 1"} {
		if !bytes.Contains(header, []byte(expected)) {
			t.Errorf("missing %s in %.800s", expected, header)
		}
	}
	opt.Jobs = 3
	if !bytes.Equal(header, emit()) {
		t.Fatal("worker count affected semantic selection")
	}
	opt.ExperimentalSemanticIR = ""
	if bytes.Contains(emit(), []byte("SNESRECOMP_SEMANTIC_")) {
		t.Fatal("unexpected semantic defaults")
	}
}
