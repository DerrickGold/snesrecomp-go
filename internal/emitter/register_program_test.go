package emitter

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// Exercise both byte and word setup followed by a real transfer. The
// indexed loads may leave the low mirror, so compare fallback as well.
func TestInterruptRegisterProgramNative(t *testing.T) {
	ctx := codegen.NewContext()
	ctx.Compact = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{0x8000: {}})
	ctx.Compact.InterruptPrograms = map[uint32]bool{0x8000: true, 0x8100: true}
	ctx.Compact.Semantic = codegen.SemanticOptions{InterruptDMA: true, InterruptRegisters: true, Gathers: true, PPUWrites: true}
	var source, table strings.Builder
	for i, name := range []string{"Scalar", "Native", "Packed", "NativeProof", "PackedProof"} {
		ctx.Compact.Semantic.SharedProofs = i >= 3
		pc := uint16(0x8000)
		if i == 2 || i == 4 {
			pc = 0x8100
		}
		fmt.Fprintf(&table, "{%d,{", i)
		for mx := 0; mx < 4; mx++ {
			m, x := uint8(mx>>1), uint8(mx&1)
			// The indirect read makes the longer WRAM alternative
			// eligible with narrow indexes and DB in a full RAM bank.
			code := []byte{0xb2, 0x08, 0x9c, 0x20, 0x43, 0xa9, 0x04}
			if m == 0 {
				code = append(code, 0)
			}
			code = append(code, 0x8d, 0x21, 0x43, 0xa5, 0x20, 0x8d, 0x22, 0x43, 0x9c, 0x24, 0x43, 0xa2, 2)
			if x == 0 {
				code = append(code, 0)
			}
			code = append(code, 0x8e, 0x25, 0x43, 0xe2, 0x20, 0xa9, 4, 0x8d, 0x0b, 0x42, // real MDMAEN
				0x9c, 0x0d, 0x21, 0x8d, 0x0d, 0x21, 0xbd, 0x21, 0, 0x8d, 0x09, 0x42, 0x8d, 0x0e, 0x21, 0x8d, 0x0e, 0x21)
			// Three adjacent plans share the observer and range checks.
			// D near the mirror edge must reject before the first write.
			code = append(code, 0xea, 0x9c, 0x12, 0x43, 0x9c, 0x13, 0x43)
			for j := byte(0); j < 4; j++ {
				code = append(code, 0xa5, 0x20+j, 0x8d, 0x0d, 0x21)
			}
			code = append(code, 0x9c, 0x09, 0x42, 0x9c, 0x09, 0x42, 0x40)
			image := make(rom.Image, 0x8000)
			copy(image[int(pc)-0x8000:], code)
			options := FunctionOptions{Name: name, StripEntryNames: true, OutlineFunctionEntry: true}
			if i > 0 {
				options.Codegen = ctx
			}
			res, err := EmitFunction(image, 0, pc, m, x, options)
			if err != nil {
				t.Fatal(err)
			}
			if i > 0 && (!strings.Contains(res.Source, "sr_compact_irq_dma_") || !strings.Contains(res.Source, "sr_compact_irq_registers_")) {
				t.Fatalf("missing guard (%s, %d): %s", name, mx, res.Source)
			}
			if strings.Contains(res.Source, "sr_compact_proof_") != (i >= 3) {
				t.Fatalf("unexpected proof selection (%s, %d): %.1000s", name, mx, res.Source)
			}
			if i > 0 && x == 1 && !strings.Contains(res.Source, "sr_compact_gather_") {
				t.Fatalf("lost bank-dependent WRAM alternative (%s, %d): %.600s", name, mx, res.Source)
			}
			if (i == 2 || i == 4) && !strings.Contains(res.Source, "sr_compact_run") {
				t.Fatal("missing packed fallback")
			}
			source.WriteString(res.Source)
			fmt.Fprintf(&table, "%s_M%dX%d,", name, m, x)
		}
		table.WriteString("}},\n")
	}
	h, c := ctx.Compact.Sources(nil)

	if !strings.Contains(c, "sr_irq_write16(0x4322u") || strings.Contains(c, "sr_irq_write8(0x420bu") {
		t.Fatal("lost pair or included transfer trigger")
	}
	if testing.Short() {
		return
	}
	cmake, err := exec.LookPath("cmake")
	if err != nil {
		t.Skip("native conformance needs CMake")
	}
	runNativeContract(t, cmake, map[string]string{
		"generated.c": source.String(), "compact_v2.h": h, "compact_v2.c": c,
		"CMakeLists.txt": `cmake_minimum_required(VERSION 3.20)
project(IrqRegisterContract LANGUAGES C CXX)
set(BUILD_TESTING OFF CACHE BOOL "" FORCE)
set(SNESRECOMP_ENABLE_IPO OFF CACHE BOOL "" FORCE)
add_compile_definitions(SNESRECOMP_COMPACT_SHIPPING=1 SNESRECOMP_WATCHDOG=0 SNESRECOMP_BLOCK_TRACE_MODE=2 SNESRECOMP_FAST_BUS=2)
add_subdirectory("${SNESRECOMP_RUNTIME_ROOT}" runtime)
add_executable(probe fixture.c compact_v2.c)
target_include_directories(probe PRIVATE "${SNESRECOMP_RUNTIME_ROOT}/src" "${SNESRECOMP_RUNTIME_ROOT}/src/runner" "${SNESRECOMP_RUNTIME_ROOT}/src/core")
target_link_libraries(probe PRIVATE snesrecomp_runtime)
set_property(TARGET probe PROPERTY LINKER_LANGUAGE CXX)
`,
		"fixture.c": `#include <string.h>
#include <stdio.h>
#include "snesrecomp/game/runtime.h"
#include "snesrecomp/game/generated_support.h"
#include "runner_state_internal.h"
#include "runner_internal.h"
#include "snes/snes.h"
#include "snes/ppu.h"
#include "compact_v2.h"
#include "generated.c"
void RtlApuLock(void) {}
void RtlApuUnlock(void) {}
const DispatchEntry g_dispatch_table[]={
` + table.String() + `};
const unsigned g_dispatch_table_count=5;
int main(void) {
 static Ppu initial,expected;
 static uint8 ram[0x20000];
 g_snes=snes_init(g_ram);
 if (!g_snes) return 1;
 g_ppu=g_snes->ppu; g_dma=g_snes->dma; initial=*g_ppu;
 Dma blank=*g_dma, dma;
 // An 8-bit STX preserves the high length byte. Exercise both
 // 2-byte and 258-byte WRAM transfers with the same low byte.
 blank.channel[2].size=0;
 blank.channel[2].aAdr=0x0200;
 Snes original=*g_snes;
 CpuState ref;
 uint64 ticks=0;
 uint16 timer=0;
 for (unsigned mx=0;mx<4;mx++) for(unsigned j=0;j<256;j++) for(unsigned trial=0;trial<4;trial++) {
  for(unsigned i=0;i<5;i++){
   CpuState cpu={0};cpu_state_init(&cpu,g_ram);
   cpu.P=(uint8)((j&~0x30u)|(mx&1?0x10:0)|(mx&2?0x20:0));
   cpu.A=0xabcd;cpu.X=0x1234;cpu.Y=0x8a;cpu.D=trial==1?0x1fdf:0;
   cpu.DB=trial==2?0x7e:0x80;cpu.emulation=0;cpu_p_to_mirrors(&cpu);
   memset(g_ram,0,0x20000);
   g_ram[9]=3;g_ram[0x300]=j^0xe1;
   g_ram[0x20]=(uint8)j;g_ram[0x21]=2;g_ram[0x23]=j^0x5a;
   g_ram[0x200+j]=j;g_ram[0x201+j]=j^0xaa;
   *g_snes=original;*g_ppu=initial;*g_dma=blank;g_snes->vTimer=0x1ff;
   if(!j && !trial)g_dma->channel[2].size=0x100;
   g_sr_runner_event_mask=trial==3?SR_EVENT_MASK_REGISTER_ACCESS:0;
   g_main_cpu_cycles_estimate=0;
   cpu_push_interrupt_frame(&cpu);
   WatchdogFrameStart();
   if(g_dispatch_table[i].variant[mx](&cpu)!=RECOMP_RETURN_NORMAL||g_recomp_stack_top)return 2;
   if(!i){ref=cpu;expected=*g_ppu;dma=*g_dma;ticks=g_main_cpu_cycles_estimate;timer=g_snes->vTimer;memcpy(ram,g_ram,sizeof ram);}
   else if(memcmp(&ref,&cpu,sizeof ref)||memcmp(&expected,g_ppu,sizeof expected)||
           memcmp(&dma,g_dma,sizeof dma)||timer!=g_snes->vTimer||
           ticks!=g_main_cpu_cycles_estimate||memcmp(ram,g_ram,sizeof ram)){
    fprintf(stderr,"mismatch mx=%u input=%u trial=%u impl=%u cpu=%d ppu=%d dma=%d "
                   "timing=%u/%u timer=%u/%u wram=%d\n",mx,j,trial,i,
            memcmp(&ref,&cpu,sizeof ref),memcmp(&expected,g_ppu,sizeof expected),
            memcmp(&dma,g_dma,sizeof dma),(unsigned)ticks,(unsigned)g_main_cpu_cycles_estimate,
            timer,g_snes->vTimer,memcmp(ram,g_ram,sizeof ram));
    return 3;
   }
  }
 }
 snes_free(g_snes);
 return 0;
}
`}, "probe")
}
