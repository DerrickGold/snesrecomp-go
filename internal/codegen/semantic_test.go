package codegen

import (
	"fmt"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestSemanticPatternBudget(t *testing.T) {
	c := NewCompactCatalog()
	for pc := 0; pc < 20; pc++ {
		for k := 9; k >= 0; k-- {
			c.UsePattern(fmt.Sprint(k), 10, uint32(pc))
		}
		c.UsePattern("duplicate", 1, 1)
	}
	selected := c.SelectPatterns()
	if len(selected) != 8 || selected["duplicate"] || selected["8"] || selected["9"] {
		t.Fatalf("unstable budget: %v", selected)
	}
	if _, err := ParseSemanticOptions("unknown"); err == nil {
		t.Fatal("invalid pass")
	}
	if opts, err := ParseSemanticOptions("calls"); err != nil || !opts.Summaries || opts.Fusion || opts.Library || opts.Forward {
		t.Fatal(opts, err)
	}
}

func TestSemanticLeafMachineState(t *testing.T) {
	c := NewCompactCatalog()
	var checks string
	for mx := 0; mx < 4; mx++ {
		for _, long := range []bool{false, true} {
			ret := ir.Return{Long: long}
			v := ir.Value{ID: 1}
			body := [][]ir.Op{{ir.Read{Seg: ir.SegRef{Kind: ir.Direct}, Out: v, Width: 1}, ir.WriteReg{Reg: ir.A, Src: v, Width: 1}, ir.SetNZ{Src: v, Width: 1}}, {ret}}
			s := (ir.RoutineFlow{Blocks: []ir.FlowBlock{{M: uint8(mx >> 1), X: uint8(mx & 1), Instructions: body, Exit: ir.FlowExit{Return: &ret, Frame: ir.CallerFrame}}}}).SummarizeLeaf()
			if s == nil {
				t.Fatal("leaf rejected")
			}
			name := c.leafHelper(s)
			if name == "" {
				t.Fatal("no generated call")
			}
			size := 2
			if long {
				size = 3
			}
			checks += fmt.Sprintf("check(%s,%d,%d);\n", name, size, mx)
		}
	}
	compileLocality(t, c, `
#define SNESRECOMP_MINIMAL_ENTRY_DIAGNOSTICS 1
#define SNESRECOMP_MINIMAL_ACTIVATION_STACK 1
#define SNESRECOMP_COUNT_WATCHDOG_HEADERS 0
#define SNESRECOMP_FAST_WRAM_CALLS 1
#define SNESRECOMP_BLOCK_TRACE_MODE 2
#include <assert.h>
#include <stdbool.h>
#include <string.h>
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/trace.h"
#include "compact_v2.h"
#undef SNESRECOMP_FAST_BUS
#define SNESRECOMP_FAST_BUS 2
#include "compact_v2.c"
uint32 g_sr_current_guest_block;
bool g_tailcall_context_valid;
int g_recomp_stack_top;
int sr_call_row(CpuState *cpu, uint16 entry, const char *caller, const SrRowCallSite *site) {
    return 42;
}
static void check(int (*call)(CpuState*,uint16,const void*), int bytes,int mx) {
    static uint8 mem[0x20000];
    DispatchEntry target = {.pc24=0x819999u};
    SrRowCallSite site = {&target,0xfffdu | ((bytes-2u)<<26)};
    for (int i=0;i<9;i++) {
        memset(mem,0xcd,sizeof mem);
        CpuState state={0};
        state.PB=0x82;state.S=0x1ff;state.A=0x7a01;state.ram=mem;
        state.m_flag=mx>>1;state.x_flag=mx&1;
        state.D=state.S+1-bytes;
        g_recomp_stack_top=2;g_sr_current_guest_block=0;
        g_tailcall_context_valid=i==1;
        if(i==2) state.m_flag^=1;
        if(i==3) state.x_flag^=1;
        if(i==4) state.S=1;
        if(i==5) state.S=0x2000;
        if(i==6) state.D=0x2100;
        if(i==7) state.emulation=1;
        if(i==8) g_recomp_stack_top=kRuntimeRecompStackCapacity;
        int result=call(&state,0x1ff,&site);
        if(i) {
            assert(result==42 && !state.host_return_valid && !g_sr_current_guest_block);
            for(int k=0;k<sizeof mem;k++) assert(mem[k]==0xcd);
        } else {
            unsigned ret=(0xfffd+bytes)&0xffff;
            assert(result==-1 && state.host_return_valid && state.S==0x1ff && state.PB==0x82);
            assert(g_recomp_stack_top==2 && g_sr_current_guest_block==target.pc24);
            assert(state.A==(0x7a00|(ret&255)) && state._flag_Z==!(ret&255));
            assert(mem[state.D]==(ret&255) && mem[state.D+1]==(ret>>8));
            if(bytes==3) assert(mem[state.D+2]==0x82);
        }
    }
}
int main(void){`+checks+`return 0;}`, false)
}

func TestSemanticForwardMachineState(t *testing.T) {
	c := NewCompactCatalog()
	mem := ir.SegRef{Kind: ir.Direct, Offset: 3}
	ops := [][]ir.Op{
		{ir.ReadReg{Reg: ir.A, Out: ir.Value{ID: 1}}, ir.Write{Seg: mem, Width: 1, Src: ir.Value{ID: 1}}},
		{ir.Read{Seg: mem, Width: 1, Out: ir.Value{ID: 2}}, ir.WriteReg{Reg: ir.X, Src: ir.Value{ID: 2}, Width: 1}, ir.SetNZ{Src: ir.Value{ID: 2}, Width: 1}},
	}
	call, n := c.GuardedForward(ops, 1, 1)
	if n != 2 {
		t.Fatal("missing guarded candidate")
	}
	compileLocality(t, c, `
#include <assert.h>
#include "snesrecomp/game/generated_support.h"
#include "compact_v2.h"
#undef SNESRECOMP_FAST_BUS
#define SNESRECOMP_FAST_BUS 2
#include "compact_v2.c"
static int accesses;
void cpu_write8(CpuState *cpu, uint8 bank, uint16 addr, uint8 data) {
    assert(!bank && addr==0x2100 && data==(uint8)cpu->A);
    accesses++;
    cpu->D=0x2200;
}
uint8 cpu_read8(CpuState *cpu, uint8 bank, uint16 addr) {
    assert(!bank && addr==0x2203);
    assert(accesses==1);accesses++;
    return 19;
}
int main(void) {
    static uint8 mem[0x20000];
    CpuState state={0}, *cpu=&state;
    state.ram=mem;
    state.m_flag=state.x_flag=1;
    for (unsigned i=0;i<=0xffff;i++) {
        state.A=i;
        state.D=0x1ffc;
        state.X=0x7777;
        `+call+`
        assert(!accesses && state.X==(uint8)i && mem[0x1fff]==(uint8)i);
        assert(state._flag_Z==!(i&255) && state._flag_N==!!(i&128));
    }
    state.D=0x20fd;
    `+call+`
    assert(accesses==2 && state.X==19);
    return 0;
}`, false)
}

func TestRecountRetiresDisplacedPatterns(t *testing.T) {
	c := NewCompactCatalog()
	c.Semantic.Boundaries = true
	c.Semantic.Profit = true
	record := func(trial *CompactCatalog, name string, n uint32) {
		for i := uint32(0); i < n; i++ {
			trial.UsePattern(name, 6, i)
		}
	}
	record(c, "state/old", 18)
	record(c, "write/a", 20)
	keep, rounds := c.ResolvePatterns(func(trial *CompactCatalog) {
		record(trial, "write/a", 20)
		record(trial, "state/old", 11)
		if trial.SemanticLibrary["write/a"] {
			record(trial, "state/new", 18)
		}
		trial.NoteSemantic("STATE_CROSS", 12)
	})
	if rounds != 2 || len(keep) != 2 || keep["state/old"] || !keep["state/new"] || !keep["write/a"] || len(c.SemanticCounts()) != 0 {
		t.Fatal(rounds, keep, c.SemanticCounts())
	}
	// Mutually exclusive shape counts can alternate. Fall back to only
	// the stable selections without exceeding the existing pattern budget.
	keep, rounds = c.ResolvePatterns(func(trial *CompactCatalog) {
		record(trial, "write/a", 20)
		if !trial.SemanticLibrary["state/old"] {
			record(trial, "state/old", 18)
		}
	})
	if rounds > 2*patternLimit || len(keep) != 1 || !keep["write/a"] {
		t.Fatal(rounds, keep)
	}
}
