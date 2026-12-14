package emitter

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Compare the real generated statements against their ordinary counterparts.
// Exercise both route representations and supply alternate live widths, a
// stack-aliasing callback, adjusted cleanup and non-local control transfers.
func TestInterruptRoutesNative(t *testing.T) {
	for _, rows := range []bool{false, true} {
		t.Run(fmt.Sprintf("direct_rows_%t", rows), func(t *testing.T) {
			ctx := codegen.NewContext()
			ctx.Compact = codegen.NewCompactCatalog()
			ctx.Compact.Semantic = codegen.SemanticOptions{InterruptDispatch: true, InterruptPhases: true, InterruptCalls: true}
			ctx.Compact.InterruptRoots = map[uint32]ir.InterruptRoot{0x8100: ir.HardwareVector}
			ctx.Compact.DirectRoutes = rows
			ctx.ShareResolvedDispatch, ctx.StripEntryNames = true, true
			var defs strings.Builder
			for i, name := range []string{"Short", "Long", "Phase"} {
				pc := uint32(0x81800a)
				target := uint32(0x818210)
				if i == 1 {
					target = 0x838400
				}
				ctx.Names[target] = name + "Target"
				if i == 2 {
					ctx.Names[target] = "ShortTarget"
				}
				for _, fast := range []bool{false, true} {
					ctx.InterruptRoutes = ir.InterruptRoutes{}
					label := "Base"
					if fast {
						label = "Fast"
						ctx.InterruptRoutes = ir.InterruptRoutes{Direct: map[uint32]uint32{pc: target}, Phases: map[uint32]uint16{pc: 0x8220}}
					}
					ctx.CurrentSite = pc
					var lines []string
					if i == 2 {
						ins := cpu65816.Instruction{Address: pc, Opcode: 0xfc, Mnemonic: "JSR", Mode: cpu65816.INDIRX, Operand: 0x8220,
							DispatchEntries: []uint32{target, 0, 0x838400}, DispatchIndexReg: "X", DispatchKind: "short"}
						lines = emitIndirectDispatch(ctx, &ins, nil)
					} else {
						var err error
						lines, err = codegen.EmitOperation(ctx, ir.Call{SourcePC: &pc, Target: &target, Long: i == 1})
						if err != nil {
							t.Fatal(err)
						}
					}
					src := strings.Join(lines, "\n")
					if strings.Contains(src, "sr_compact_irq_") != fast {
						t.Fatalf("wrong selection %s", src)
					}
					fmt.Fprintf(&defs, "static RecompReturn %s%s(CpuState *cpu){ uint16 _entry_s=cpu->S; RecompStackPush(\"fixture\");\n%s\nRecompStackPop(); return RECOMP_RETURN_NORMAL; }\n", label, name, src)
				}
			}
			for i := 0; i < 4; i++ {
				fmt.Fprintf(&defs, "RecompReturn ShortTarget_M%dX%d(CpuState *c){return observe(c,%d);}\n", i>>1, i&1, i)
				fmt.Fprintf(&defs, "RecompReturn LongTarget_M%dX%d(CpuState *c){return observe(c,%d);}\n", i>>1, i&1, i+4)
			}
			h, c := ctx.Compact.SourcesWithRegistry(nil, []codegen.DispatchRow{{Address: 0x8100}})
			if !strings.Contains(c, "sr_dispatch_vector_row") || !strings.Contains(h, "SEMANTIC_IRQ_PHASE 1") {
				t.Fatal("no vector or phase")
			}
			if testing.Short() {
				return
			}
			cmake, err := exec.LookPath("cmake")
			if err != nil {
				t.Skip("native conformance needs CMake")
			}
			runNativeContract(t, cmake, map[string]string{
				"compact_v2.h": h, "compact_v2.c": c, "handlers.h": defs.String(),
				"CMakeLists.txt": `cmake_minimum_required(VERSION 3.20)
project(InterruptRoutes LANGUAGES C CXX)
set(BUILD_TESTING OFF CACHE BOOL "" FORCE)
set(SNESRECOMP_ENABLE_IPO OFF CACHE BOOL "" FORCE)
add_compile_definitions(SNESRECOMP_COMPACT_SHIPPING=1 SNESRECOMP_WATCHDOG=0 SNESRECOMP_BLOCK_TRACE_MODE=2)
add_subdirectory("${SNESRECOMP_RUNTIME_ROOT}" runtime)
add_executable(probe fixture.c compact_v2.c)
target_link_libraries(probe PRIVATE snesrecomp_runtime)
set_property(TARGET probe PROPERTY LINKER_LANGUAGE CXX)
`,
				"fixture.c": `#include <stdio.h>
#include <string.h>
#include "snesrecomp/game/runtime.h"
#include "snesrecomp/game/generated_support.h"
#include "compact_v2.h"
void RtlApuLock(void) {}
void RtlApuUnlock(void) {}
static unsigned test, entry;
static RecompReturn observe(CpuState *cpu, unsigned slot) {
    CpuReturnScope *s=g_cpu_return_scope;
    entry=slot+1;
    g_ram[0]=cpu->PB;
    g_ram[1]=cpu->host_return_valid;
    g_ram[2]=s?s->frame_bytes:0;
    if(s){
        memcpy(g_ram+4,&s->continuation,4);
        memcpy(g_ram+8,&s->entry_stack,2);
        memcpy(g_ram+10,&s->caller_stack_limit,2);
        if(test==1)s->adjusted_return=1;
    }
    g_ram[cpu->S+1]^=0x55;
    cpu->S+=5;cpu->PB=42;
    switch(test){
    case 2:return RECOMP_RETURN_PARKED_WAIT;
    case 3:return RECOMP_RETURN_TAILCALL;
    case 4:return (RecompReturn)2;
    case 5:return RECOMP_RETURN_OWNED_UNWIND;
    default:return RECOMP_RETURN_NORMAL;
    }
}
#include "handlers.h"
const DispatchEntry g_dispatch_table[]={
 {0x8100,{ShortTarget_M0X0,ShortTarget_M0X1,ShortTarget_M1X0,ShortTarget_M1X1}},
 {0x8200,{LongTarget_M0X0,LongTarget_M0X1,LongTarget_M1X0,LongTarget_M1X1}},
};
const unsigned g_dispatch_table_count=2;
typedef struct Result {CpuState cpu;unsigned seen, result;uint8 ram[0x2000];} Result;
static Result run(unsigned k,unsigned fast,unsigned mx,unsigned index,unsigned emu){
    Result r={0};
    SrCallee base[]={BaseShort,BaseLong,BasePhase},opt[]={FastShort,FastLong,FastPhase};
    CpuState *cpu=&r.cpu;
    memset(g_ram,0x4a,0x2000);cpu_state_init(cpu,g_ram);
    cpu->emulation=emu;cpu->S=0x1ffe;cpu->PB=0x81;cpu->P=(mx<<4);
    cpu_p_to_mirrors(cpu);cpu->X=index;entry=0;
    WatchdogFrameStart();
    r.result=(fast?opt:base)[k](cpu);
    r.seen=entry;memcpy(r.ram,g_ram,sizeof r.ram);
    return r;
}
int main(void){
 for(test=0;test<6;test++) for(unsigned k=0;k<3;k++) for(unsigned mx=0;mx<4;mx++)
  for(unsigned i=0;i<6;i++) for(unsigned emu=0;emu<2;emu++){
   Result a=run(k,0,mx,i,emu),b=run(k,1,mx,i,emu);
   if(g_cpu_return_scope || g_recomp_stack_top || a.seen!=b.seen || a.result!=b.result ||
     memcmp(&a.cpu,&b.cpu,sizeof a.cpu)||memcmp(a.ram,b.ram,sizeof a.ram)){
     fprintf(stderr,"mismatch case %u kind %u mx %u index %u emu %u\n",test,k,mx,i,emu);return 1;
   }
  }
 test=0;
 for(unsigned mx=0;mx<4;mx++){
    CpuState cpu={0};cpu_state_init(&cpu,g_ram);cpu.S=0x1ff0;cpu.P=mx<<4;cpu_p_to_mirrors(&cpu);
    if(sr_compact_interrupt_from(&cpu,0x8100,cpu.S,0x1234)!=0 || entry!=mx+1)return 2;
    if(sr_compact_interrupt_from(&cpu,0x8200,cpu.S,0x1234)!=0 || entry!=mx+5)return 3;
    if(sr_dispatch_vector_row(&cpu,0x8100,cpu.S,0x1234,1)!=0 || entry!=mx+1)return 4;
    if(sr_dispatch_vector_row(&cpu,0x8200,cpu.S,0x1234,42)!=0 || entry!=mx+5)return 5;
 }
 return 0;
}
`}, "probe")
		})
	}
}
