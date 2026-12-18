package emitter

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/config"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestInlineArgsNativeExecution(t *testing.T) {
	if testing.Short() {
		t.Skip("native conformance build")
	}
	cmake, err := exec.LookPath("cmake")
	if err != nil {
		t.Skip("native conformance needs CMake and C/C++")
	}

	// Two consecutive calls exercise both a short and a long frame. Each
	// consumes three bytes that would otherwise decode as BRK and RTI.
	image := make(rom.Image, 0x8000)
	copy(image, []byte{
		0x20, 0x00, 0x81, 0x00, 0xff, 0x40, 0xc8, // JSR $8100, data, INY
		0x22, 0x20, 0x81, 0x00, 0x00, 0xff, 0x40, 0xc8, // JSL $008120, data, INY
		0x6b, // RTL
	})
	// PLX, STX dp, INX x3, PHX, return. The 8-bit version only moves
	// the low byte and leaves the high byte on the stack. Neither wraps.
	copy(image[0x100:], []byte{0xfa, 0x86, 0x10, 0xe8, 0xe8, 0xe8, 0xda, 0x60})
	copy(image[0x120:], []byte{0xfa, 0x86, 0x12, 0xe8, 0xe8, 0xe8, 0xda, 0x6b})
	cfg := &config.Config{
		InlineArgsFor: map[uint16]uint16{0x8100: 3},
		InlineArgs:    map[uint16]uint16{0x8007: 3},
	}
	ctx := codegen.NewContext()
	var entries []config.Entry
	var table strings.Builder
	for _, root := range []struct {
		name string
		pc   uint16
	}{{"Caller", 0x8000}, {"ShortArgs", 0x8100}, {"LongArgs", 0x8120}} {
		ctx.Names[uint32(root.pc)] = root.name
		fmt.Fprintf(&table, "{0x%04xu,{", root.pc)
		for m := uint8(0); m < 2; m++ {
			for x := uint8(0); x < 2; x++ {
				entries = append(entries, config.Entry{Name: root.name, Start: root.pc, EntryMX: config.MX{M: m, X: x}})
				fmt.Fprintf(&table, "%s_M%dX%d,", root.name, m, x)
			}
		}
		table.WriteString("}},\n")
	}
	source, err := EmitBank(image, 0, entries, BankOptions{Context: ctx, Decode: DecodeOptionsFromConfig(0, cfg)})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(source, "g_cpu_brk_hook") {
		t.Fatal("inline argument decoded as executable BRK")
	}
	runNativeContract(t, cmake, map[string]string{
		"generated.c": source,
		"CMakeLists.txt": `cmake_minimum_required(VERSION 3.20)
project(InlineArgsConformance LANGUAGES C CXX)
set(BUILD_TESTING OFF CACHE BOOL "" FORCE)
set(SNESRECOMP_ENABLE_IPO OFF CACHE BOOL "" FORCE)
add_subdirectory("${SNESRECOMP_RUNTIME_ROOT}" runtime)
add_executable(inline_args_contract fixture.c)
target_link_libraries(inline_args_contract PRIVATE snesrecomp_runtime)
set_property(TARGET inline_args_contract PROPERTY LINKER_LANGUAGE CXX)
`,
		"fixture.c": `#include <stdio.h>
#include "snesrecomp/game/bootstrap.h"
#include "snesrecomp/game/runtime.h"
#include "snesrecomp/game/generated_support.h"
#include "generated.c"
void RtlApuLock(void) {}
void RtlApuUnlock(void) {}
const DispatchEntry g_dispatch_table[] = {
` + table.String() + `};
const unsigned g_dispatch_table_count = sizeof(g_dispatch_table)/sizeof(g_dispatch_table[0]);

int main(void) {
    for (unsigned mx = 0; mx < 4; ++mx) {
        cpu_state_init(&g_cpu, g_ram);
        g_cpu.emulation = 0;
        g_cpu.P = (mx & 2 ? CPU_P_M : 0) | (mx & 1 ? CPU_P_X : 0);
        cpu_p_to_mirrors(&g_cpu);
        g_cpu.S = 0x1ff;
        g_cpu.Y = 17;
        for (int i = 0x10; i < 0x14; ++i) g_ram[i] = 0xcc;
        cpu_push_jsl_return_frame(&g_cpu);
        RecompReturn r = g_dispatch_table[0].variant[mx](&g_cpu);
        /* Original pushed words are $8002 and $800a, even though the
           continuation PCs skip three bytes. The last PHX left $800d. */
        const unsigned hi = mx & 1 ? 0xcc : 0x80;
        if (r != RECOMP_RETURN_NORMAL || g_ram[0x10] != 2 || g_ram[0x11] != hi ||
            g_ram[0x12] != 10 || g_ram[0x13] != hi || g_ram[0x1fa] != 13 ||
            g_ram[0x1fb] != 0x80 || g_ram[0x1fc] != 0 || g_cpu.Y != 19 ||
            g_cpu.S != 0x1ff || g_recomp_stack_top || g_cpu_return_scope) {
            fprintf(stderr, "mx=%u result=%d pushed=%02x%02x/%02x%02x Y=%04x S=%04x\n",
                    mx, r, g_ram[0x11], g_ram[0x10], g_ram[0x13], g_ram[0x12], g_cpu.Y, g_cpu.S);
            return 1;
        }
    }
    return 0;
}
`,
	}, "inline_args_contract")
}
