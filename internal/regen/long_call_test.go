package regen

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Exercise actual generated callers, including alternate paths to the same JSR.
// The callee may use RTS or tail-jump across a bank into an RTL. No continuation
// after the PER/JML is named in the configuration.
func TestConstructedLongCalls(t *testing.T) {
	if testing.Short() {
		t.Skip("native conformance build")
	}
	cmake, err := exec.LookPath("cmake")
	if err != nil {
		t.Skip("native conformance needs CMake")
	}
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	image := make([]byte, 0x10000)
	caller := func(at int, call ...byte) {
		// PHP / REP #$10 / TSX / STX $20; capture S again after the call,
		// then restore the saved S even for the intentionally unconsumed PHK.
		b := append([]byte{0x08, 0xc2, 0x10, 0xba, 0x86, 0x20}, call...)
		copy(image[at:], append(b, 0xba, 0x86, 0x22, 0xa6, 0x20, 0x9a, 0x28, 0x60))
	}
	caller(0, 0x22, 0, 0x81, 1)                            // JSL $01:8100
	caller(0x20, 0xa5, 0x24, 0xf0, 1, 0x4b, 0x20, 0, 0x81) // optional PHK, then JSR
	caller(0x40, 0x4b, 0x62, 3, 0, 0x5c, 0, 0x81, 1)       // PHK / PER +3 / JML
	// LDA $25 / BNE rts / JML $01:8100 / RTS
	copy(image[0x100:], []byte{0xa5, 0x25, 0xd0, 4, 0x5c, 0, 0x81, 1, 0x60})
	image[0x8100] = 0x6b
	copy(image[0x7fc0:], "SYNTHETIC LONG CALLS ")
	image[0x7fd5], image[0x7fd7], image[0x7ffd] = 0x20, 6, 0x80
	romPath := write("test.sfc", image)
	write("bank00.cfg", []byte(`bank = 00
func Direct 8000 entry_mx:1,1
func Mixed 8020 entry_mx:1,1
func Relative 8040 entry_mx:1,1
`))
	write("bank01.cfg", []byte("bank = 01\n"))
	for _, mode := range []string{"normal", "compact"} {
		if _, err := Run(Options{
			ROMPath: romPath, ConfigDir: dir, OutputDir: filepath.Join(dir, mode),
			Jobs: 2, CompactCode: mode == "compact",
		}); err != nil {
			t.Fatal(err)
		}
	}
	write("main.c", []byte(`#include <stdio.h>
#include "example_game.h"
#include "snesrecomp/game/bootstrap.h"
#include "snesrecomp/game/runtime.h"
#include "snesrecomp/game/cpu.h"
extern void Direct(CpuState *), Mixed(CpuState *), Relative(CpuState *);
static int exercise(void (*call)(CpuState *), int phk, int rts, int delta) {
    cpu_state_init(&g_cpu, g_ram);
    g_cpu.emulation = 0;
    g_ram[0x22] = g_ram[0x23] = 0;
    g_ram[0x24] = phk;
    g_ram[0x25] = rts;
    cpu_push_jsr_return_frame(&g_cpu);
    call(&g_cpu);
    int before = g_ram[0x20] | g_ram[0x21] << 8;
    int after = g_ram[0x22] | g_ram[0x23] << 8;
    printf("S %04x -> %04x, PB %02x, expected delta %d\n", before, after, g_cpu.PB, delta);
    return before == 0x1fc && after == before + delta && g_cpu.PB == 0;
}
int main(void) {
    static uint8 image[65536];
    FILE *file = fopen("test.sfc", "rb");
    if (!file || fread(image, 1, sizeof image, file) != sizeof image) return 1;
    fclose(file);
    if (ExampleRegisterGame() != SR_RESULT_OK || !SnesInit(image, sizeof image)) return 2;
    int ok = exercise(Direct, 0, 0, 0) && exercise(Mixed, 1, 0, 0) &&
             exercise(Mixed, 1, 1, -1) && exercise(Mixed, 0, 1, 0) &&
             exercise(Relative, 1, 0, 0);
    SnesShutdown();
    return !ok;
}
`))
	write("CMakeLists.txt", []byte(`cmake_minimum_required(VERSION 3.16)
project(longcalls LANGUAGES C CXX)
set(BUILD_TESTING OFF CACHE BOOL "")
add_subdirectory("${RT}" runtime EXCLUDE_FROM_ALL)
set(adapter "${RT}/examples/minimal_game")
enable_testing()
foreach(mode normal compact)
    file(GLOB bank "${mode}/*.c")
    add_executable(${mode} main.c "${adapter}/game_module.c" ${bank})
    target_include_directories(${mode} PRIVATE "${adapter}")
    target_link_libraries(${mode} PRIVATE snesrecomp::runtime)
    add_test(NAME ${mode} COMMAND ${mode} WORKING_DIRECTORY "${CMAKE_CURRENT_SOURCE_DIR}")
endforeach()
`))
	runGeneratedTests(t, cmake, dir)
}

func runGeneratedTests(t *testing.T, cmake, dir string) {
	t.Helper()
	rt, err := filepath.Abs("../../runtime")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-S", ".", "-B", "build", "-DRT=" + filepath.ToSlash(rt), "-DCMAKE_BUILD_TYPE=Release"},
		{"--build", "build", "--parallel", "4", "--config", "Release"},
		{"-E", "chdir", "build", "ctest", "-C", "Release", "--output-on-failure"},
	} {
		cmd := exec.Command(cmake, args...)
		cmd.Dir = dir
		if data, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, data)
		}
	}
}
