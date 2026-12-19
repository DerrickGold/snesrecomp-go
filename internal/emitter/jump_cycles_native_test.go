package emitter

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// A jump has no return frame, so a guest loop built from jumps runs in
// constant stack space. Interpreters rely on it: every command handler ends by
// jumping back to the fetch routine. The generated program must not keep one C
// activation per jump, whether or not any analysis recognized the loop.
func TestJumpCyclesUseConstantHostStackNative(t *testing.T) {
	const tick = 0x019000 // fixture routine recording the host stack position
	image := make(rom.Image, 0x10000)
	put := func(pc uint32, bytes ...byte) {
		copy(image[(pc>>16)*0x8000+pc&0x7fff:], bytes)
	}
	// JSL loop; INC $20; RTS
	outer := func(pc, loop uint32) { put(pc, 0x22, byte(loop), byte(loop>>8), byte(loop>>16), 0xe6, 0x20, 0x60) }
	// Two banks jumping directly to each other.
	outer(0x008000, 0x008010)
	put(0x008010, 0x22, 0, 0x90, 1, 0xca, 0xd0, 1, 0x6b, 0x5c, 0, 0xa0, 1) // JSL Tick; DEX; BNE +1; RTL; JML RingB
	put(0x01a000, 0x5c, 0x10, 0x80, 0)
	// The dispatcher pushes its target and returns into it.
	outer(0x008100, 0x008110)
	put(0x008110, 0x22, 0, 0x90, 1, 0x5c, 0, 0xa1, 1)    // JSL Tick; JML Select
	put(0x01a100, 0x8b, 0xf4, 0x1f, 0x81, 0x6b)          // PHB; PEA Step-1; RTL
	put(0x008120, 0xca, 0xd0, 1, 0x6b, 0x4c, 0x10, 0x81) // DEX; BNE +1; RTL; JMP Fetch
	// A resolved table whose handlers jump back, directly or through a bank.
	for i, back := range [][]byte{{0x4c, 0x10, 0x82}, {0x5c, 0, 0xa2, 1}} {
		base := uint32(0x008200 + i*0x100)
		outer(base, base+0x10)
		put(base+0x10, 0x22, 0, 0x90, 1, 0xa2, 0, 0, 0x7c, 0x40, byte(base>>8)) // JSL Tick; LDX #0; JMP (table,X)
		put(base+0x40, 0x50, byte(base>>8))
		put(base+0x50, append([]byte{0x88, 0xd0, 1, 0x6b}, back...)...) // DEY; BNE +1; RTL; jump back
	}
	put(0x01a200, 0x5c, 0x10, 0x83, 0)

	roots := []struct {
		name string
		pc   uint32
	}{
		{"RingOuter", 0x008000}, {"RingA", 0x008010}, {"RingB", 0x01a000},
		{"PushedOuter", 0x008100}, {"Fetch", 0x008110}, {"Step", 0x008120}, {"Select", 0x01a100},
		{"TableOuter", 0x008200}, {"TableLoop", 0x008210}, {"TableHandler", 0x008250},
		{"MixedOuter", 0x008300}, {"MixedLoop", 0x008310}, {"MixedHandler", 0x008350}, {"MixedBack", 0x01a200},
	}
	table := func(pc uint32) decoder.DispatchAuth {
		return decoder.DispatchAuth{Count: 1, IndexReg: "X", TableBases: []uint16{uint16(pc)}}
	}
	decode := decoder.Options{IndirectDispatch: map[uint32]decoder.DispatchAuth{0x008217: table(0x8240), 0x008317: table(0x8340)}}

	for _, outline := range []bool{false, true} {
		t.Run(map[bool]string{false: "inline", true: "outlined"}[outline], func(t *testing.T) {
			ctx := codegen.NewContext()
			ctx.OutlineTailTransfers = outline
			ctx.Names[tick] = "Tick"
			for _, root := range roots {
				ctx.Names[root.pc] = root.name
			}
			var source, declarations, rows, bytes strings.Builder
			declarations.WriteString("RecompReturn Tick(CpuState *cpu);\n#define Tick_M0X0 Tick\n#define Tick_M0X1 Tick\n#define Tick_M1X0 Tick\n#define Tick_M1X1 Tick\n")
			for _, root := range roots {
				fmt.Fprintf(&rows, "{0x%06xu,{", root.pc)
				for m := uint8(0); m < 2; m++ {
					for x := uint8(0); x < 2; x++ {
						f, err := EmitFunction(image, byte(root.pc>>16), uint16(root.pc), m, x, FunctionOptions{
							Name: root.name, Codegen: ctx, UnresolvedAllowed: true, Decode: decode})
						if err != nil {
							t.Fatal(err)
						}
						source.WriteString(f.Source)
						fmt.Fprintf(&declarations, "RecompReturn %s_M%dX%d(CpuState *cpu);\n", root.name, m, x)
						fmt.Fprintf(&rows, "%s_M%dX%d,", root.name, m, x)
					}
				}
				rows.WriteString("}},\n")
			}
			for i, b := range image {
				if b != 0 {
					fmt.Fprintf(&bytes, "[%d]=%d,", i, b)
				}
			}
			if testing.Short() {
				t.Skip("native conformance")
			}
			cmake, err := exec.LookPath("cmake")
			if err != nil {
				t.Skip("native conformance needs CMake")
			}
			runNativeContract(t, cmake, map[string]string{
				"generated.c": source.String(), "funcs.h": declarations.String(),
				"CMakeLists.txt": `cmake_minimum_required(VERSION 3.20)
project(JumpCycles LANGUAGES C CXX)
set(BUILD_TESTING OFF CACHE BOOL "" FORCE)
set(SNESRECOMP_ENABLE_IPO OFF CACHE BOOL "" FORCE)
add_subdirectory("${SNESRECOMP_RUNTIME_ROOT}" runtime)
add_executable(jump_cycles fixture.c)
target_link_libraries(jump_cycles PRIVATE snesrecomp_runtime)
set_property(TARGET jump_cycles PROPERTY LINKER_LANGUAGE CXX)
`,
				"fixture.c": `#include <stdint.h>
#include <stdio.h>
#include "snesrecomp/game/cpu.h"
#include "snesrecomp/game/bootstrap.h"
#include "snesrecomp/game/runtime.h"
#include "snesrecomp/game/trace.h"
#include "snesrecomp/game/generated_support.h"
#include "funcs.h"
#include "generated.c"
extern bool g_fail;
void RtlApuLock(void) {} void RtlApuUnlock(void) {}
static const uint8 fixture_rom[0x10000]={` + bytes.String() + `};
const DispatchEntry g_dispatch_table[]={` + rows.String() + `};
const unsigned g_dispatch_table_count=sizeof(g_dispatch_table)/sizeof(g_dispatch_table[0]);
static unsigned ticks; static int deepest; static uintptr_t high, low;
NOINLINE RecompReturn Tick(CpuState *cpu) {
  volatile char here; const uintptr_t at=(uintptr_t)&here;
  if(!ticks++) high=low=at;
  if(at<low) low=at;
  if(at>high) high=at;
  if(g_recomp_stack_top>deepest) deepest=g_recomp_stack_top;
  cpu->S=(uint16)(cpu->S+3);
  return RECOMP_RETURN_NORMAL;
}
int main(void) {
  static const struct { const char *name; RecompReturn (*run)(CpuState *); } loops[]={
    {"long jumps",RingOuter_M0X0},{"pushed target",PushedOuter_M0X0},
    {"jump table",TableOuter_M0X0},{"jump table and long jump",MixedOuter_M0X0}};
  const unsigned steps=4000; int bad=0;
  g_rom=fixture_rom;
  for(unsigned i=0;i<4;++i) {
    CpuState cpu; cpu_state_init(&cpu,g_ram); cpu.emulation=0; cpu.P=0; cpu_p_to_mirrors(&cpu);
    cpu.S=0x1ffd; cpu.PB=0; cpu.DB=0; cpu.X=cpu.Y=steps; cpu.host_return_valid=1;
    ticks=0; deepest=0; high=low=0; g_ram[0x20]=g_ram[0x21]=0; g_recomp_stack_top=0;
    WatchdogFrameStart();
    const RecompReturn r=loops[i].run(&cpu);
    const int ok=r==RECOMP_RETURN_NORMAL&&cpu.S==0x1fff&&ticks==steps&&g_ram[0x20]==1&&!g_ram[0x21]&&
      !g_recomp_stack_top&&!g_cpu_return_scope&&!g_fail&&high-low<4096&&deepest<8;
    fprintf(stderr,"%s: %s result=%d S=%04x steps=%u host-stack=%lu activations=%d\n",loops[i].name,
      ok?"ok":"NESTS",(int)r,cpu.S,ticks,(unsigned long)(high-low),deepest);
    bad|=!ok; g_fail=false; g_recomp_stack_top=0; g_cpu_return_scope=NULL;
  }
  return bad;
}
`}, "jump_cycles")
		})
	}
}
