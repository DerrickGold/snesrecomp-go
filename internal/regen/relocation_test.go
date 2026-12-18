package regen

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// Check PB, nested calls and live data in an executed WRAM
// routine. Keep the callee out of the bank configuration to exercise
// automatic call discovery. No commercial image or firmware is involved.
func TestGeneratedRelocatedSuperFXCaller(t *testing.T) {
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
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	image := make([]byte, 0x10000)
	copy(image[0x7fc0:], "SYNTHETIC CODE COPY  ")
	image[0x7fd5], image[0x7fd6], image[0x7fd7], image[0x7ffd] = 0x20, 0x13, 6, 0x80
	image[0x7fde], image[0x7fdf] = 0xff, 0xff
	copy(image, []byte{0x22, 0x00, 0x32, 0x7e, 0x60}) // JSL $7E:3200 / RTS
	bytes := []byte{
		0x20, 0x04, 0x32, 0x6b, // JSR $3204 / RTL
		0x4b, 0x68, 0x85, 0x20, // PHK / PLA / STA $20
		0xaf, 0x20, 0x32, 0x7e, 0x85, 0x21, // LDA $7E3220 / STA $21 (live)
		0x60,
	}
	copy(image[0x8000:], bytes)
	path := write("test.sfc", image)
	write("bank00.cfg", []byte("bank = 00\nfunc Start 8000 entry_mx:1,1\n"))
	write("bank7e.cfg", []byte("bank = 7e\n"))
	opt := Options{ROMPath: path, ConfigDir: dir, Jobs: 2, SuperFX: true, Relocations: []rom.Relocation{{Source: 0x018000, Destination: 0x7e3200, Length: len(bytes)}}}
	for _, mode := range []string{"normal", "compact"} {
		opt.CompactCode = mode == "compact"
		opt.OutputDir = filepath.Join(dir, mode)
		if _, err := Run(opt); err != nil {
			t.Fatal(err)
		}
	}
	write("main.c", []byte(`#include <stdio.h>
#include <string.h>
#include "example_game.h"
#include "snesrecomp/game/bootstrap.h"
#include "snesrecomp/game/runtime.h"
#include "snesrecomp/game/cpu.h"
extern void Start(CpuState *);
int main(void) {
    static uint8 image[65536];
    FILE *file = fopen("test.sfc","rb");
    if (!file || fread(image,1,sizeof image,file)!=sizeof image) return 1;
    fclose(file);
    if (ExampleRegisterGame()!=SR_RESULT_OK || !SnesInit(image,sizeof image)) return 2;
    memcpy(g_ram+0x3200,image+0x8000,15);
    for (int i = 0; i < 2; ++i) {
        cpu_state_init(&g_cpu, g_ram);
        g_cpu.emulation=0;
        g_ram[0x20]=g_ram[0x21]=0;
        g_ram[0x3220]=0x45+i;
        cpu_push_jsr_return_frame(&g_cpu);
        Start(&g_cpu);
        if (g_ram[0x20]!=0x7e || g_ram[0x21]!=0x45+i || g_cpu.PB!=0) {
            fprintf(stderr,"Got %02x, %02x, PB=%02x\n",g_ram[0x20],g_ram[0x21],g_cpu.PB);
            return 3;
        }
    }
    SnesShutdown();
    return 0;
}
`))
	write("CMakeLists.txt", []byte(`cmake_minimum_required(VERSION 3.16)
project(relocation LANGUAGES C CXX)
set(BUILD_TESTING OFF CACHE BOOL "")
set(SNESRECOMP_SUPERFX ON CACHE BOOL "")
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
