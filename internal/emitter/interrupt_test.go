package emitter

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestSoftwareInterruptWidths(t *testing.T) {
	image := make(rom.Image, 0x8000)
	copy(image[0x7fe4:], []byte{0x00, 0x80, 0x20, 0x80}) // COP and BRK
	for j, load := range []byte{0xa9, 0xa2} {            // LDA and LDX
		copy(image[j*0x20:], []byte{
			0xe2, 0x30, load, 0x12, load, 0x00, // a wide decode would land on BRK
			0xc2, 0x30, load, 0x34, 0x00, // high byte would look like BRK
			0x40, // RTI
		})
	}
	if got := SoftwareInterrupts(image); !got.BRK || !got.COP {
		t.Fatalf("lost handler after width changes: %+v", got)
	}
}

func TestInterruptRoots(t *testing.T) {
	image := make(rom.Image, 0x10000)
	copy(image[0x7fea:], []byte{0, 0x80, 0, 0, 0x20, 0x80})
	copy(image, []byte{0x22, 0x13, 0x81, 1, 0x40})
	copy(image[0x20:], []byte{0x5c, 0x22, 0x81, 1})
	want := map[uint32]ir.InterruptRoot{0x8000: ir.HardwareVector, 0x8020: ir.HardwareVector, 0x018113: ir.CalledHandler, 0x018122: ir.JumpedHandler}
	got := InterruptRoots(image)
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("missing %06x in %v", k, got)
		}
	}
	for _, end := range []byte{0x60, 0x6b, 0xea, 0x00} {
		image[4] = end
		if got := InterruptRoots(image); got[0x18113] != ir.NoInterrupt {
			t.Fatalf("non-RTI continuation %x accepted: %v", end, got)
		}
	}
}

// A real stack alias changes the saved D word. Returning cached registers
// instead of reading the stack would lose this write. Change the high byte
// of A as well so the 8-bit pull must merge with the live high byte.
func interruptImage(m uint8) rom.Image {
	image := make(rom.Image, 0x8000)
	code := []byte{0x08, 0x8b, 0x4b, 0xab, 0x48, 0xda, 0x5a, 0x0b, 0xa9, 0x5c}
	if m == 0 {
		code = append(code, 0xa5)
	}
	code = append(code, 0x83, 1, 0xeb, 0xe8, 0xc8, 0x2b, 0x7a, 0xfa, 0x68, 0xab, 0x28, 0x40)
	copy(image, code)
	return image
}

func TestInterruptFrameNative(t *testing.T) {
	if testing.Short() {
		t.Skip("native conformance build")
	}
	cmake, err := exec.LookPath("cmake")
	if err != nil {
		t.Skip("native conformance needs cmake")
	}
	ctx := codegen.NewContext()
	ctx.Compact = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{0x8000: {}})
	ctx.Compact.InterruptRoots = map[uint32]ir.InterruptRoot{0x8000: ir.HardwareVector, 0x8100: ir.HardwareVector}
	ctx.Compact.Semantic.InterruptFrames = true
	var source, table strings.Builder
	for i, name := range []string{"Scalar", "Native", "Packed"} {
		pc := uint16(0x8000)
		if i == 2 {
			pc = 0x8100
		}
		fmt.Fprintf(&table, "{%d,{", i)
		for mx := 0; mx < 4; mx++ {
			m, x := uint8(mx>>1), uint8(mx&1)
			options := FunctionOptions{Name: name, StripEntryNames: true, OutlineFunctionEntry: true}
			if i > 0 {
				options.Codegen = ctx
			}
			image := interruptImage(m)
			copy(image[0x100:], image[:128])
			result, err := EmitFunction(image, 0, pc, m, x, options)
			if err != nil {
				t.Fatal(err)
			}
			if n := strings.Count(result.Source, "sr_compact_interrupt_"); i > 0 && n != 2 || i == 0 && n != 0 {
				t.Fatalf("%s: %d frame calls\n%s", name, n, result.Source)
			}
			if i == 2 && !strings.Contains(result.Source, "sr_compact_run") {
				t.Fatalf("no packed execution in %s", result.Source)
			}
			source.WriteString(result.Source)
			fmt.Fprintf(&table, "%s_M%dX%d,", name, m, x)
		}
		table.WriteString("}},\n")
	}
	h, c := ctx.Compact.Sources(nil)
	runNativeContract(t, cmake, map[string]string{
		"generated.c": source.String(), "compact_v2.h": h, "compact_v2.c": c,
		"CMakeLists.txt": `cmake_minimum_required(VERSION 3.20)
project(InterruptFrameContract LANGUAGES C CXX)
set(BUILD_TESTING OFF CACHE BOOL "" FORCE)
set(SNESRECOMP_ENABLE_IPO OFF CACHE BOOL "" FORCE)
add_compile_definitions(SNESRECOMP_COMPACT_SHIPPING=1 SNESRECOMP_WATCHDOG=0 SNESRECOMP_BLOCK_TRACE_MODE=2)
add_subdirectory("${SNESRECOMP_RUNTIME_ROOT}" runtime)
add_executable(irq_contract fixture.c compact_v2.c)
target_link_libraries(irq_contract PRIVATE snesrecomp_runtime)
set_property(TARGET irq_contract PROPERTY LINKER_LANGUAGE CXX)
`,
		"fixture.c": `#include <string.h>
#include <stdio.h>
#include "snesrecomp/game/runtime.h"
#include "snesrecomp/game/generated_support.h"
#include "compact_v2.h"
#include "generated.c"
void RtlApuLock(void) {}
void RtlApuUnlock(void) {}
const DispatchEntry g_dispatch_table[]={
` + table.String() + `};
const unsigned g_dispatch_table_count=3;
int main(void){
 static uint8 expected[0x20000];
 for(unsigned mx=0;mx<4;mx++) for(unsigned old=0;old<256;old++) for(unsigned trial=0;trial<4;trial++) {
  CpuState reference={0};
  for(unsigned i=0;i<3;i++){
   CpuState cpu={0};
   memset(g_ram,0xd3,sizeof expected);
   cpu_state_init(&cpu,g_ram);
   cpu.P=(uint8)((old&~0x30u)|(mx&1?0x10:0)|(mx&2?0x20:0));
   cpu.A=0xabcd;cpu.X=0xb734;cpu.Y=0x8934;cpu.D=0x7ff1;cpu.DB=0x53;cpu.PB=old&0x80;
   cpu.emulation=trial==3;
   cpu_p_to_mirrors(&cpu);
   cpu.S=trial==0?0x1fff:trial==1?0x1ffe:0x0300;
   cpu_push_interrupt_frame(&cpu);
   g_ram[cpu.S+1]=(uint8)old;
   if(sr_interrupt_stack_ready(&cpu)!=(trial!=3))return 1;
   WatchdogFrameStart();
   if(g_dispatch_table[i].variant[mx](&cpu)!=RECOMP_RETURN_NORMAL||g_recomp_stack_top)return 2;
   if(!i){reference=cpu;memcpy(expected,g_ram,sizeof expected);}
   else if(memcmp(&cpu,&reference,sizeof cpu)||memcmp(g_ram,expected,sizeof expected)){
    fprintf(stderr,"frame mismatch mode=%u P=%u trial=%u implementation=%u S=%04x D=%04x A=%04x\n",mx,old,trial,i,cpu.S,cpu.D,cpu.A);
    return 3;
   }
  }
 }
 return 0;
}
`,
	}, "irq_contract")
}
