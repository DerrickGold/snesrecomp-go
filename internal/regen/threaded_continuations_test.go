package regen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestThreadedContinuations(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("compact-code.json", []byte(`"shipping"`))
	const cfg = "bank = 00\nfunc Root 8000 entry_mx:0,0\nfunc Next 8800 entry_mx:0,0\nfunc Last 8900 entry_mx:0,0\n"
	put("bank00.cfg", []byte(cfg))
	image := make([]byte, 0x8000)
	// Call two scripts whose first handler is shared but whose tails differ.
	copy(image, []byte{0xa2, 0, 0x86, 0xfc, 0, 0, 0xa2, 0x10, 0x86, 0xfc, 0, 0, 0x60})
	copy(image[0x600:], []byte{0, 0x87, 0, 0x88, 0, 0x89})
	copy(image[0x610:], []byte{0, 0x87, 0, 0x89})
	// PHX / LDX $04 / BEQ skip / STA $08,X / PLX / INX / INX / JMP ($0000,X).
	// The STA can alias the saved index, so both pull and live read must remain.
	copy(image[0x700:], []byte{0xda, 0xa6, 4, 0xf0, 2, 0x95, 8, 0xfa, 0xe8, 0xe8, 0x7c, 0, 0})
	copy(image[0x800:], []byte{0xe8, 0xe8, 0x7c, 0, 0})
	image[0x900] = 0x60
	put("data.sfc", image)
	o := Options{ROMPath: filepath.Join(dir, "data.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"), CompactCode: true,
		ExperimentalThreadedTargets: true, ExperimentalNativeHotPaths: true, ExperimentalInternalTails: true, AllowStubs: true}
	emit := func(enabled bool, jobs int) (string, Report) {
		t.Helper()
		o.ExperimentalThreadedLinks, o.Jobs = enabled, jobs
		report, err := Run(o)
		if err != nil {
			t.Fatal(err)
		}
		s, err := os.ReadFile(filepath.Join(o.OutputDir, "bank00_v2.c"))
		if err != nil {
			t.Fatal(err)
		}
		return string(s), report
	}
	old, baseline := emit(false, 1)
	got, r := emit(true, 1)
	other, _ := emit(true, 4)
	if other != got {
		t.Fatal("worker-dependent handlers")
	}
	if strings.Contains(old, "sr_try_threaded_jump") || baseline.FinalEntries != r.FinalEntries {
		t.Fatal("changed legacy output or roots")
	}
	for _, needle := range []string{"sr_try_threaded_jump(", "_trap_target == 0x008800u", "_trap_target == 0x008900u", "goto L_8800_M0X0;", "goto L_8900_M0X0;", "sr_indirect_tail_transfer(", "cpu_read16_bank_wrap(cpu, cpu->PB, _trap_pointer)"} {
		if !strings.Contains(got, needle) {
			t.Errorf("missing %s", needle)
		}
	}
	// The region must still link across packed operations, and a
	// conditional replacement must keep ownership of its public entry.
	put("compact-hot-pcs.txt", []byte("008000\n"))
	packed, _ := emit(true, 2)
	if !strings.Contains(packed, "sr_try_threaded_jump(") || !strings.Contains(packed, "sr_compact_run") {
		t.Error("missing guarded packed dispatch")
	}
	put("bank00.cfg", []byte(cfg+"hle_func_if 8800 OtherBody OtherReady source\n"))
	hooked, _ := emit(true, 2)
	if !strings.Contains(hooked, "OtherReady") || strings.Contains(hooked, "_trap_target == 0x008800u && sr_try_threaded_jump") {
		t.Error("conditional hook bypassed")
	}
	o.ExperimentalThreadedTargets = false
	if _, err := Run(o); err == nil || !strings.Contains(err.Error(), "threaded-targets") {
		t.Fatalf("missing dependency check: %v", err)
	}
}
