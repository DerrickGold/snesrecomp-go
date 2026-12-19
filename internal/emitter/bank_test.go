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

func TestBankDefaultContextRetainsAllFunctionDemands(t *testing.T) {
	image := make(rom.Image, 0x10000)
	copy(image, []byte{0x22, 0x00, 0x80, 0x01, 0x60})        // JSL $01:8000; RTS
	copy(image[0x10:], []byte{0x22, 0x10, 0x80, 0x01, 0x60}) // JSL $01:8010; RTS
	entries := []config.Entry{
		{Name: "First", Start: 0x8000, EntryMX: config.MX{M: 1, X: 1}},
		{Name: "Second", Start: 0x8010, EntryMX: config.MX{M: 1, X: 1}},
	}
	implicit, err := EmitBank(image, 0, entries, BankOptions{})
	if err != nil {
		t.Fatal(err)
	}
	explicit, err := EmitBank(image, 0, entries, BankOptions{Context: codegen.NewContext()})
	if err != nil {
		t.Fatal(err)
	}
	if implicit != explicit {
		t.Error("default context must emit the same declarations and bodies as an explicit empty context")
	}
	for _, pc := range []uint16{0x8000, 0x8010} {
		for m := 0; m < 2; m++ {
			for x := 0; x < 2; x++ {
				declaration := fmt.Sprintf("RecompReturn bank_01_%04X_M%dX%d(CpuState *cpu);", pc, m, x)
				if !strings.Contains(implicit, declaration) {
					t.Errorf("default context lost demanded declaration %s", declaration)
				}
			}
		}
	}
}

func TestBankOrderForwardDeclarationsAndAlias(t *testing.T) {
	image := make(rom.Image, 0x8000)
	copy(image, []byte{0x60, 0xEA, 0x60})
	entries := []config.Entry{
		{Name: "First", Start: 0x8000, EntryMX: config.MX{M: 1, X: 1}},
		{Name: "Second", Start: 0x8002, EntryMX: config.MX{M: 1, X: 1}},
	}
	source, err := EmitBank(image, 0, entries, BankOptions{Context: codegen.NewContext()})
	if err != nil {
		t.Fatal(err)
	}
	firstDecl := strings.Index(source, "RecompReturn First_M1X1(CpuState *cpu);")
	secondDecl := strings.Index(source, "RecompReturn Second_M1X1(CpuState *cpu);")
	firstBody := strings.Index(source, "RecompReturn First_M1X1(CpuState *cpu) {")
	if firstDecl < 0 || secondDecl <= firstDecl || firstBody <= secondDecl {
		t.Fatalf("forward declaration/body order is wrong:\n%s", source)
	}
	if !strings.Contains(source, "void First(CpuState *cpu)") || !strings.Contains(source, "First_M1X1(cpu)") {
		t.Errorf("named alias is missing:\n%s", source)
	}
}

// A vector entered through its void alias has a guest interrupt frame but
// no paired host return. Its jump must reach the RTI before the alias exits.
func TestInterruptAliasFollowsJumpNative(t *testing.T) {
	if testing.Short() {
		t.Skip("native conformance")
	}
	cmake, err := exec.LookPath("cmake")
	if err != nil {
		t.Skip("native conformance needs CMake")
	}
	image := make(rom.Image, 0x10000)
	copy(image, []byte{0x5c, 0x00, 0x81, 0x01})    // JML $01:8100
	copy(image[0x8100:], []byte{0xe6, 0x16, 0x40}) // INC $16; RTI
	vector, err := EmitBank(image, 0, []config.Entry{{Name: "I_NMI", Start: 0x8000}}, BankOptions{})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := EmitBank(image, 1, []config.Entry{{Start: 0x8100}}, BankOptions{})
	if err != nil {
		t.Fatal(err)
	}
	runNativeContract(t, cmake, map[string]string{
		"vector.c": vector, "handler.c": handler,
		"CMakeLists.txt": `cmake_minimum_required(VERSION 3.20)
project(InterruptAlias LANGUAGES C CXX)
set(BUILD_TESTING OFF CACHE BOOL "" FORCE)
set(SNESRECOMP_ENABLE_IPO OFF CACHE BOOL "" FORCE)
add_subdirectory("${SNESRECOMP_RUNTIME_ROOT}" runtime)
add_executable(interrupt_alias fixture.c vector.c handler.c)
target_link_libraries(interrupt_alias PRIVATE snesrecomp_runtime)
set_property(TARGET interrupt_alias PROPERTY LINKER_LANGUAGE CXX)
`,
		"fixture.c": `#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/bootstrap.h"
#include "snesrecomp/game/runtime.h"
#include "snesrecomp/game/generated_support.h"
void RtlApuLock(void) {}
void RtlApuUnlock(void) {}
void I_NMI(CpuState *cpu);
const DispatchEntry g_dispatch_table[] = {{0, {NULL}}};
const unsigned g_dispatch_table_count = 0;
int main(void) {
  CpuState cpu;
  cpu_state_init(&cpu, g_ram);
  cpu.emulation = 0;
  cpu.P = 0;
  cpu_p_to_mirrors(&cpu);
  cpu.S = 0x1ff0;
  cpu_push_interrupt_frame(&cpu);
  WatchdogFrameStart();
  I_NMI(&cpu);
  return cpu.S != 0x1ff0 || g_recomp_stack_top || g_ram[0x16] != 1 ||
         cpu_take_tailcall_return_context(NULL, NULL);
}
`,
	}, "interrupt_alias")
}
