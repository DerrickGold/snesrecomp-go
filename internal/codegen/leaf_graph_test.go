package codegen

import (
	"fmt"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// The direct-page load aliases the low return byte. Both branches change
// registers. One stores a byte, the other may require a full call restart.
func TestLeafGraphMachineState(t *testing.T) {
	for _, boundary := range []bool{false, true} {
		t.Run(fmt.Sprintf("trim=%t", boundary), func(t *testing.T) { checkLeafGraphMachineState(t, boundary) })
	}
}

func checkLeafGraphMachineState(t *testing.T, boundary bool) {
	c := NewCompactCatalog()
	c.Semantic.Boundaries = boundary
	var calls strings.Builder
	for mx := 0; mx < 4; mx++ {
		m, x := uint8(mx>>1), uint8(mx&1)
		for _, long := range []bool{false, true} {
			ret := ir.Return{Long: long}
			v := ir.Value{ID: 1}
			w := ir.Value{ID: 2}
			f := ir.RoutineFlow{ComposedScalars: true, Blocks: []ir.FlowBlock{
				{PC: 0x818000, M: m, X: x, Instructions: [][]ir.Op{
					{ir.Read{Seg: ir.SegRef{Kind: ir.Direct}, Width: 1, Out: v}, ir.WriteReg{Reg: ir.A, Width: 1, Src: v}},
					{ir.ShiftRun{Kind: ir.ASL, Width: 1, WriteWidth: 1, Count: 2}},
					{ir.CondBranch{Flag: ir.C, TakeIf: 1}},
				}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{
					{Kind: ir.FlowNext, Target: 1, PC: 0x818003, M: m, X: x},
					{Kind: ir.FlowTaken, Target: 2, PC: 0x818010, M: m, X: x},
				}}},
				{PC: 0x818003, M: m, X: x, Instructions: [][]ir.Op{
					{ir.ReadReg{Reg: ir.A, Out: w}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Offset: 5}, Width: 1, Src: w}},
					{ir.IncReg{Reg: ir.X, Delta: 2}}, {ret},
				}, Exit: ir.FlowExit{Return: &ret, Frame: ir.CallerFrame}},
				{PC: 0x818010, M: m, X: x, Instructions: [][]ir.Op{
					{ir.IncReg{Reg: ir.Y, Delta: -1}}, {ret},
				}, Exit: ir.FlowExit{Return: &ret, Frame: ir.CallerFrame}},
			}}
			for partial := 0; partial <= 1; partial++ {
				if partial != 0 {
					f.Blocks[2].Exit = ir.FlowExit{Frame: ir.CalleeFrame, Call: &ir.Call{}}
					f.Blocks[2].Instructions = [][]ir.Op{{ir.Call{}}}
				}
				s := f.SummarizeCalls(partial != 0)
				if s == nil || s.Graph.Partial != (partial != 0) {
					t.Fatal("missing proof")
				}
				name := c.leafHelper(s)
				if name == "" {
					t.Fatal("missing scalar emission")
				}
				size := 2
				if long {
					size++
				}
				fmt.Fprintf(&calls, "check(%s,%d,%d,%d);\n", name, mx, size, partial)
			}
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
static int fallback;
int sr_call_row(CpuState *cpu, uint16 entry, const char *caller, const SrRowCallSite *site) {
    fallback++;
    return 42;
}
static void check(int (*fn)(CpuState*,uint16,const void*),int mx,int bytes,int partial) {
    static uint8 mem[0x20000], gold[0x20000];
    DispatchEntry target={.pc24=0x818000u};
    memset(mem,0x5a,sizeof mem);
    for(unsigned v=0;v<260;v++) {
        const unsigned ret=0xff00 | (v&255);
        SrRowCallSite site={&target, (ret-bytes) | ((bytes-2u)<<26)};
        CpuState state={0};
        state.A=0xa52f; state.X=(0xfffe + v)&0xffff; state.Y=v;
        state.P=0xc4; state._flag_V=1; state._flag_Z=1;
        state.ram=mem; state.S=0x1ff; state.PB=0x84;
        state.m_flag=mx>>1; state.x_flag=mx&1;
        const unsigned low=state.S+1-bytes;
        state.D=low;
        if(v==256) state.D=0x1ffb;
        if(v==257) state.m_flag^=1;
        if(v==258) state.x_flag^=1;
        if(v==259) state.emulation=1;
        g_recomp_stack_top=2;
        g_sr_current_guest_block=0x805599;
        fallback=0;
        memset(mem+low,0x5a,8);
        memcpy(gold,mem,sizeof mem);
        CpuState orig;
        memcpy(&orig,&state,sizeof orig);
        int result=fn(&state,0x1ff,&site);
        if(v>=256 || (partial && (v&64))) {
            assert(result==42 && fallback==1 && !memcmp(&state,&orig,sizeof orig));
            assert(!memcmp(gold,mem,sizeof mem) && g_sr_current_guest_block==0x805599);
            continue;
        }
        assert(result==-1 && fallback==0 && g_recomp_stack_top==2);
        gold[low]=ret;gold[low+1]=ret>>8;
        if(bytes==3) gold[low+2]=orig.PB;
        orig.host_return_valid=1;
        orig.A=(orig.A & 0xff00)|gold[low];
        for(int j=0;j<2;j++) {
            orig._flag_C=(orig.A>>7)&1;
            orig.A=(orig.A&0xff00)|((orig.A<<1)&255);
        }
        unsigned mask=orig.x_flag?255:65535;
        unsigned sign=(mask+1)/2;
        if(orig._flag_C) {
            orig.Y=(orig.Y-1)&mask;
            orig._flag_N=!!(orig.Y&sign);orig._flag_Z=!orig.Y;
            assert(g_sr_current_guest_block==0x818010);
        } else {
            gold[low+5]=orig.A;
            orig.X=(orig.X+2)&mask;
            orig._flag_N=!!(orig.X&sign);orig._flag_Z=!orig.X;
            assert(g_sr_current_guest_block==0x818003);
        }
        assert(!memcmp(gold,mem,sizeof mem));
        assert(!memcmp(&state,&orig,sizeof orig));
    }
}
int main(void) {
`+calls.String()+`return 0;}`, false)
}
