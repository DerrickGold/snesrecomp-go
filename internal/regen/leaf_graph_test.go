package regen

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestSemanticCallGraphPipeline(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("compact-code.json", []byte(`"shipping"`))
	write("bank00.cfg", []byte("bank = 00\nfunc Entry 8000 entry_mx:1,1\nfunc Diamond 8020 entry_mx:1,1\nfunc Early 8040 entry_mx:1,1\n"))
	rom := make([]byte, 0x8000)
	copy(rom, []byte{0x20, 0x20, 0x80, 0x20, 0x40, 0x80, 0x60})
	// ASL A twice, BCS to the other return. The shift run needs
	// the composed scalar check. The second routine has an I/O arm.
	copy(rom[0x20:], []byte{0x0a, 0x0a, 0xb0, 0x02, 0xe8, 0x60, 0xc8, 0x60})
	copy(rom[0x40:], []byte{0xd0, 0x02, 0xc8, 0x60, 0x8d, 0x00, 0x21, 0x60})
	write("data.sfc", rom)
	opt := Options{ROMPath: filepath.Join(dir, "data.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"), CompactCode: true, ExperimentalDirectRoutes: true, AllowStubs: true, Jobs: 1}
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(opt.OutputDir, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	emit := func(mode string, full, partial bool) []byte {
		t.Helper()
		opt.ExperimentalSemanticIR = mode
		if _, err := Run(opt); err != nil {
			t.Fatal(err)
		}
		h := read("compact_v2.h")
		if bytes.Contains(h, []byte("SEMANTIC_GRAPH_CALL 1")) != full ||
			bytes.Contains(h, []byte("SEMANTIC_PARTIAL_CALL 1")) != partial {
			t.Fatalf("unexpected summaries in %s: %.1000s", mode, h)
		}
		return append(h, read("compact_v2.c")...)
	}
	legacy := emit("calls", false, false)
	emit("calls,graphs", true, false)
	both := emit("calls,partial", true, true)
	if !bytes.Contains(both, []byte("leaf_retry:")) {
		t.Fatal("missing ordinary-call fallback")
	}
	state := emit("calls,partial,profit", true, true)
	if !bytes.Contains(state, []byte("} state = {")) || !bytes.Contains(state, []byte("leaf_retry:")) {
		t.Fatal("profit must imply selective state transfer with ordinary fallback")
	}
	opt.Jobs = 3
	if !bytes.Equal(state, emit("calls,partial,live,boundaries,profit", true, true)) {
		t.Fatal("explicit state passes or worker count affected output")
	}
	if !bytes.Equal(both, emit("calls,partial", true, true)) {
		t.Fatal("worker count affected graph output")
	}
	if !bytes.Equal(legacy, emit("calls", false, false)) {
		t.Fatal("graph state leaked into control")
	}
}
