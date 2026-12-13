package regen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWholeRunRegen(t *testing.T) {
	if _, err := Run(Options{ExperimentalWholeRunLocals: true}); err == nil || !strings.Contains(err.Error(), "--experimental-whole-run-locals") {
		t.Fatalf("missing whole run prerequisite: %v", err)
	}
	for _, opt := range []Options{{ExperimentalWholeRuns: -1}, {ExperimentalWholeRuns: 1}, {ExperimentalWholeRuns: 1, CompactCode: true, ConfigDir: t.TempDir()}} {
		if _, err := Run(opt); err == nil || !strings.Contains(err.Error(), "--experimental-whole-runs") {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	rom := make([]byte, 0x8000)
	// Two cold blocks with different immediate operands and the same bus
	// effect. Their shared native helper should own the entire packed body.
	copy(rom, []byte{0xa9, 4, 0x85, 0x20, 0xe8, 0x60})
	copy(rom[0x10:], []byte{0xa9, 7, 0x85, 0x21, 0xe8, 0x60})
	for name, data := range map[string][]byte{
		"rom.sfc":             rom,
		"compact-hot-pcs.txt": []byte("008020\n"),
		"compact-code.json":   []byte("\"shipping\"\n"),
		"bank00.cfg":          []byte("bank = 00\nfunc First 8000 entry_mx:1,1\nfunc Second 8010 entry_mx:1,1\n"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var placement string
	exercise := func(budget, jobs int, locals bool) string {
		t.Helper()
		out := t.TempDir()
		_, err := Run(Options{ROMPath: filepath.Join(dir, "rom.sfc"), ConfigDir: dir, OutputDir: out, CompactCode: true, ExperimentalPackedPlacement: placement, ExperimentalWholeRuns: budget, ExperimentalWholeRunLocals: locals, Jobs: jobs})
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
	plain := exercise(0, 1, false)
	if strings.Contains(plain, "WHOLE_RUNS") || !strings.Contains(plain, "sr_compact_sequence_") {
		t.Fatal("default generation changed")
	}
	compiled := exercise(1, 2, false)
	if !strings.Contains(compiled, "WHOLE_RUNS 1\n") || !strings.Contains(compiled, "WHOLE_SITES 2\n") || strings.Contains(compiled, "sr_compact_sequence_") || !strings.Contains(compiled, "sr_compact_whole_0(cpu, 7u, 33u);") {
		t.Fatal(compiled)
	}
	if exercise(1, 1, false) != compiled {
		t.Fatal("whole run changed with worker count")
	}
	local := exercise(1, 2, true)
	if strings.Contains(compiled, "WHOLE_RUN_LOCALS") || strings.Contains(compiled, "} local;") || !strings.Contains(local, "WHOLE_RUN_LOCALS 1") ||
		!strings.Contains(local, "} local;") || !strings.Contains(local, "sr_compact_whole_0(cpu, 7u, 33u);") || local != exercise(1, 1, true) {
		t.Fatal("local mode must preserve the direct ABI and worker determinism")
	}
	placement = filepath.Join(dir, "placement.json")
	if err := os.WriteFile(placement, []byte(`{"native_units":100,"preferred_pcs":[32768,65536]}`), 0600); err != nil {
		t.Fatal(err)
	}
	placed := exercise(0, 1, false)
	if placed != exercise(0, 3, false) || !strings.Contains(placed, "PLACEMENT_STEPS 6\n") || !strings.Contains(placed, "WHOLE_SITES 2\n") || !strings.Contains(placed, "sr_compact_whole_0(cpu, 7u, 33u);") {
		t.Fatal("bad placement or unstable operand binding")
	}
}
