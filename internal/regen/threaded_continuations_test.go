package regen

import (
	"fmt"
	"os"
	"os/exec"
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

// The handler saves the script index, follows a callback pointer in its
// operand, then advances over both words. The callback is an open call.
// Only the jump after the real PLX can become a guarded continuation.
func TestThreadedCallbackResume(t *testing.T) {
	dir := t.TempDir()
	put := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("compact-code.json", []byte(`"shipping"`))
	put("bank00.cfg", []byte("bank = 00\nfunc Root 8000 entry_mx:0,0\nfunc Script 8700 entry_mx:0,0\nfunc Callback 8800 entry_mx:0,0\nfunc Next 8900 entry_mx:0,0\nfunc Other 8a00 entry_mx:0,0\n"))
	put("bank01.cfg", []byte("bank = 01\n"))
	image := make([]byte, 0x10000)
	copy(image, []byte{0xa2, 0, 0x86, 0xfc, 0, 0, 0xe6, 0x48, 0x60})
	copy(image[0x600:], []byte{0, 0x87, 0x10, 0x86, 0, 0x89})
	copy(image[0x60c:], []byte{0, 0x8a})
	copy(image[0x610:], []byte{0, 0x88})
	// PHX / LDY $02,X / TYX / JSR ($0000,X) / PLX / INX x4 / JMP ($0000,X).
	copy(image[0x700:], []byte{0xda, 0xbc, 2, 0, 0xbb, 0xfc, 0, 0, 0xfa, 0xe8, 0xe8, 0xe8, 0xe8, 0x7c, 0, 0})
	// Count callbacks. When $40 is nonzero, rewrite the saved X at
	// 3,S so the continuation at $860c replaces the one at $8604.
	copy(image[0x800:], []byte{0xe6, 0x42, 0xa5, 0x40, 0xf0, 5, 0xa9, 8, 0x86, 0x83, 3, 0x60})
	copy(image[0x900:], []byte{0xe6, 0x44, 0x60})
	copy(image[0xa00:], []byte{0xe6, 0x46, 0x60})
	copy(image[0x7fc0:], "THREADED CALLBACK    ")
	image[0x7fd5], image[0x7fd7], image[0x7ffd] = 0x20, 6, 0x80
	put("data.sfc", image)
	o := Options{ROMPath: filepath.Join(dir, "data.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "native"), CompactCode: true,
		ExperimentalThreadedTargets: true, ExperimentalNativeHotPaths: true, ExperimentalInternalTails: true, AllowStubs: true}
	for _, packed := range []bool{false, true} {
		if packed {
			o.OutputDir = filepath.Join(dir, "packed")
			put("compact-hot-pcs.txt", []byte("008000\n"))
		}
		var baseline Report
		for _, enabled := range []bool{false, true} {
			o.ExperimentalThreadedLinks = enabled
			r, err := Run(o)
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(o.OutputDir, "bank00_v2.c"))
			if err != nil {
				t.Fatal(err)
			}
			source := string(data)
			if !enabled {
				baseline = r
				if strings.Contains(source, "sr_try_threaded_jump(") {
					t.Fatal("unexpected continuation with the optimization disabled")
				}
				continue
			}
			if r.FinalEntries != baseline.FinalEntries {
				t.Fatal("a speculative continuation changed the root set")
			}
			const edge = "_trap_target == 0x008900u && sr_try_threaded_jump("
			_, handler, found := strings.Cut(source, "L_8700_M0X0:")
			caller, body, resume := strings.Cut(handler, "L_8708_M0X0:")
			next, _, end := strings.Cut(body, "L_8708_M0X1:")
			if !found || !resume || !end || !strings.Contains(caller, "cpu_dispatch_paired_tail_from(cpu, _indirect_target") ||
				!strings.Contains(caller, "case 3: goto L_8708_M1X1;") {
				t.Fatalf("missing live callback or width-specific return, packed=%t", packed)
			}
			read := "cpu_read16_bank_wrap(cpu, cpu->PB, _trap_pointer)"
			if strings.Count(source, "sr_try_threaded_jump(") != 1 || !strings.Contains(next, edge) ||
				!strings.Contains(next, "goto L_8900_M0X0;") || !strings.Contains(next, "sr_indirect_tail_transfer(") ||
				strings.Count(next, read) != 1 || strings.Index(next, read) > strings.Index(next, edge) ||
				packed != strings.Contains(next, "sr_compact_run") {
				t.Fatalf("missing callback continuation or live fallback, packed=%t:\n%s", packed, next)
			}
		}
		// Compile the same callback and stack alias fixture again with the
		// cursor specialization. Keep both generations in the execution test.
		combined := o
		combined.OutputDir += "_callback"
		combined.ExperimentalDirectRoutes = true
		combined.ExperimentalSemanticIR = "callbacks"
		if _, err := Run(combined); err != nil {
			t.Fatal(err)
		}
		src, err := os.ReadFile(filepath.Join(combined.OutputDir, "bank00_v2.c"))
		if err != nil || !strings.Contains(string(src), "sr_compact_indexed_cursor_") {
			t.Fatalf("missing native cursor, packed=%t err=%v", packed, err)
		}
	}
	t.Run("execute", func(t *testing.T) {
		if testing.Short() {
			t.Skip("native conformance build")
		}
		cmake, err := exec.LookPath("cmake")
		if err != nil {
			t.Skip("native conformance needs CMake")
		}
		// Interpose only on the generated bank. Count the branches actually
		// taken by the unmodified runtime, including a live stack alias.
		put("main.c", []byte(`#include <stdio.h>
#include <string.h>
#include "example_game.h"
#include "snesrecomp/game/bootstrap.h"
#include "snesrecomp/game/runtime.h"
#include "snesrecomp/game/cpu.h"
extern RecompReturn Root_M0X0(CpuState *);
static int linked;

int probe_threaded_jump(CpuState *cpu, uint32 entry, uint32 mx, uint32 site) {
    int result = sr_try_threaded_jump(cpu, entry, mx, site);
    linked += result;
    return result;
}

int main(void) {
    static uint8 image[65536];
    FILE *file = fopen("data.sfc", "rb");
    if (!file || fread(image, 1, sizeof image, file) != sizeof image) return 1;
    fclose(file);
    if (ExampleRegisterGame() != SR_RESULT_OK || !SnesInit(image, sizeof image)) return 2;
    for (int alias = 0; alias < 2; alias++) {
        memset(&g_ram[0x40], 0, 10);
        cpu_state_init(&g_cpu, g_ram);
        g_cpu.emulation = 0;
        g_cpu.P = 0;
        cpu_p_to_mirrors(&g_cpu);
        g_cpu.S = 0x1ffd;
        g_cpu.PB = g_cpu.DB = 0;
        g_cpu.host_return_valid = 1;
        cpu_write16(&g_cpu, 0, 0x1ffe, 0x1234);
        g_ram[0x40] = alias;
        linked = 0;
        RecompReturn r = Root_M0X0(&g_cpu);
        if (r != RECOMP_RETURN_NORMAL || g_cpu.S != 0x1fff || g_recomp_stack_top ||
            g_cpu_return_scope || g_ram[0x42] != 1 || g_ram[0x44] != !alias ||
            g_ram[0x46] != alias || g_ram[0x48] != 1 || linked != !alias) {
            fprintf(stderr, "alias=%d r=%d S=%04x callback=%d predicted=%d alternate=%d "
                    "return=%d linked=%d stack=%d\\n", alias, r, g_cpu.S, g_ram[0x42],
                    g_ram[0x44], g_ram[0x46], g_ram[0x48], linked, g_recomp_stack_top);
            return 3;
        }
    }
    SnesShutdown();
    return 0;
}
`))
		put("CMakeLists.txt", []byte(`cmake_minimum_required(VERSION 3.16)
project(threaded LANGUAGES C CXX)
set(BUILD_TESTING OFF CACHE BOOL "")
add_compile_definitions(
    SNESRECOMP_COMPACT_SHIPPING=1 SNESRECOMP_MINIMAL_ACTIVATION_STACK=1
    SNESRECOMP_TRACE=0 SNESRECOMP_TRACE_RECORDER=0 SNESRECOMP_WATCHDOG=0)
add_subdirectory("${RT}" runtime EXCLUDE_FROM_ALL)
set(adapter "${RT}/examples/minimal_game")
enable_testing()
foreach(mode native packed native_callback packed_callback)
    file(GLOB bank "${mode}/*.c")
    set_source_files_properties("${mode}/bank00_v2.c" PROPERTIES COMPILE_DEFINITIONS "sr_try_threaded_jump=probe_threaded_jump")
    add_executable(${mode} main.c "${adapter}/game_module.c" ${bank})
    target_include_directories(${mode} PRIVATE "${adapter}")
    target_link_libraries(${mode} PRIVATE snesrecomp::runtime)
    add_test(NAME ${mode} COMMAND ${mode} WORKING_DIRECTORY "${CMAKE_CURRENT_SOURCE_DIR}")
endforeach()
`))
		runGeneratedTests(t, cmake, dir)
	})
}

// Changing the child's address and operands must not require a new rule.
func TestThreadedReturnRelocation(t *testing.T) {
	for _, loc := range []uint16{0x8800, 0x8d40} {
		for _, packed := range []bool{false, true} {
			dir := t.TempDir()
			put := func(name string, data []byte) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			put("compact-code.json", []byte("\"shipping\""))
			put("bank00.cfg", []byte(fmt.Sprintf("bank = 00\nfunc Root 8000 entry_mx:0,0\nfunc Script 8700 entry_mx:0,0\nfunc Child %04x entry_mx:0,0\nfunc Next 8900 entry_mx:0,0\n", loc)))
			put("bank01.cfg", []byte("bank = 01\n"))
			if packed {
				put("compact-hot-pcs.txt", []byte("008000\n"))
			}
			image := make([]byte, 0x10000)
			copy(image, []byte{0xa2, 0, 0x86, 0xfc, 0, 0, 0xe6, 0x48, 0x60})
			copy(image[0x600:], []byte{0, 0x87, 0x10, 0x86, 0, 0x89})
			copy(image[0x610:], []byte{byte(loc), byte(loc >> 8)})
			copy(image[0x700:], []byte{0xda, 0xbc, 2, 0, 0xbb, 0xfc, 0, 0, 0xfa, 0xe8, 0xe8, 0xe8, 0xe8, 0x7c, 0, 0})
			// LDX dp / LDA dp,X / CMP #limit / BCS done / STA dp / LDA dp,X / BEQ done / INC dp / done: RTS.
			copy(image[loc-0x8000:], []byte{0xa6, 0x36, 0xb5, 0x0a, 0xc9, byte(loc), 4, 0xb0, 8, 0x85, 0x22, 0xb5, 0x12, 0xf0, 2, 0xe6, 0x42, 0x60})
			copy(image[0x900:], []byte{0xe6, 0x44, 0x60})
			copy(image[0x7fc0:], "THREADED RETURN      ")
			image[0x7fd5], image[0x7fd7], image[0x7ffd] = 0x20, 6, 0x80
			put("data.sfc", image)
			o := Options{ROMPath: filepath.Join(dir, "data.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"), CompactCode: true, ExperimentalSemanticIR: "callbacks", ExperimentalDirectRoutes: true, ExperimentalPackedFlow: packed, ExperimentalThreadedTargets: true, ExperimentalNativeHotPaths: true, ExperimentalInternalTails: true, AllowStubs: true}
			for _, enabled := range []bool{false, true} {
				o.ExperimentalThreadedLinks = enabled
				if _, err := Run(o); err != nil {
					t.Fatal(err)
				}
				source := func(file string) string {
					v, e := os.ReadFile(filepath.Join(o.OutputDir, file))
					if e != nil {
						t.Fatal(e)
					}
					return string(v)
				}
				bank := source("bank00_v2.c")
				helper := source("compact_v2.c")
				call := strings.Contains(bank, "sr_call_indexed_guarded(cpu, _entry_s, 0x008705u")
				test := strings.Contains(helper, fmt.Sprintf("target == 0x%06xu", loc))
				def := strings.Contains(source("compact_v2.h"), "sr_compact_indexed_return_")
				cursor := strings.Contains(bank, "sr_compact_indexed_cursor_")
				if enabled != cursor {
					t.Fatalf("cursor detected=%t, enabled=%t packed=%t", cursor, enabled, packed)
				}
				if enabled != call || enabled != test || enabled != def {
					t.Fatalf("loc=%04x packed=%t enabled=%t call=%t target=%t prototype=%t", loc, packed, enabled, call, test, def)
				}
			}
		}
	}
}
