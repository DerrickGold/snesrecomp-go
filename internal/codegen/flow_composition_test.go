package codegen

import (
	"fmt"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

const checkedCPU = `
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
`

func TestNestedMachineState(t *testing.T) {
	c := NewCompactCatalog()
	c.Semantic.Boundaries = true
	// Three levels. Each long call must push its own caller bank. Read
	// the innermost push through direct page before returning to the root.
	v := ir.Value{ID: 1}
	effects := map[Variant]*ir.LeafSummary{{0x838000, 0, 0}: {Long: true, Body: [][]ir.Op{
		{ir.Read{Seg: ir.SegRef{Kind: ir.Direct}, Width: 1, Out: v}, ir.WriteReg{Reg: ir.A, Width: 1, Src: v}},
	}}}
	flows := map[Variant]*ir.RoutineFlow{}
	for _, pc := range []uint32{0x818000, 0x828000} {
		target := pc + 0x10000
		call := ir.Call{SourcePC: &pc, Target: &target, Long: true}
		ret := ir.Return{Long: true}
		flows[Variant{pc, 0, 0}] = &ir.RoutineFlow{Blocks: []ir.FlowBlock{
			{PC: pc, Instructions: [][]ir.Op{{call}}, Exit: ir.FlowExit{Call: &call, Frame: ir.CalleeFrame, Edges: []ir.FlowEdge{{Kind: ir.FlowResume, PC: pc + 4, Target: 1}}}},
			{PC: pc + 4, Instructions: [][]ir.Op{{ir.IncReg{Reg: ir.X, Delta: 1}}, {ret}}, Exit: ir.FlowExit{Return: &ret, Frame: ir.CallerFrame}},
		}}
	}
	ComposeNested(effects, flows)
	s := effects[Variant{0x818000, 0, 0}]
	if s == nil || s.Graph.Depth != 2 || s.Graph.Calls != 2 || s.Graph.ExtraBytes != 6 {
		t.Fatal("nested lookup")
	}
	name := c.leafHelper(s)
	if name == "" {
		t.Fatal("empty helper")
	}
	compileLocality(t, c, checkedCPU+`
int main(void){
    static uint8 mem[0x20000];
    DispatchEntry target={.pc24=0x818000u};
    SrRowCallSite site={&target, 0x84a023u | (1u<<26)};
    for(int i=0;i<5;i++) {
        memset(mem,0,sizeof mem);
        CpuState s={0};s.ram=mem;s.S=0x1ff;s.D=0x1f9;s.PB=0x84;s.A=0x5766;
        if(i==1)s.S=7;
        if(i==2)s.D=0x2000;
        if(i==3)s.x_flag=1;
        g_recomp_stack_top=i==4?kRuntimeRecompStackCapacity-2:2;
        g_sr_current_guest_block=0;
        CpuState orig;memcpy(&orig,&s,sizeof s);fallback=0;
        int out=`+name+`(&s,s.S,&site);
        if(i) {
            assert(out==42 && fallback==1 && !memcmp(&orig,&s,sizeof s));
            for(int j=0;j<0x20000;j++)assert(!mem[j]);
            assert(g_sr_current_guest_block==0);
        }else{
            assert(out==-1 && !fallback && s.S==0x1ff && s.PB==0x84 && s.host_return_valid && s.X==2 && s.A==0x5782);
            const uint8 expected[]={3,0x80,0x82,3,0x80,0x81,0x26,0xa0,0x84};
            assert(!memcmp(mem+0x1f7,expected,9));
            assert(g_sr_current_guest_block==0x818004);
        }
    }
    return 0;
}
`, false)
}

func TestCountedMachineState(t *testing.T) {
	c := NewCompactCatalog()
	var checks strings.Builder
	for mx := 0; mx < 4; mx++ {
		m, x := uint8(mx>>1), uint8(mx&1)
		width := 2 - int(x)
		r := ir.X
		v, w := ir.Value{ID: 1}, ir.Value{ID: 2}
		for _, step := range []int{1, 2, -1, -2} {
			body := [][]ir.Op{
				{ir.Read{Seg: ir.SegRef{Kind: ir.Direct, Index: &r}, Width: 1, Out: v}, ir.WriteReg{Reg: ir.A, Width: 1, Src: v}},
				{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Index: &r, Offset: 1}, Width: 1, Src: v}},
				{ir.IncReg{Reg: r, Delta: step}},
			}
			flag := ir.N
			if step > 0 {
				body = append(body, []ir.Op{ir.ReadReg{Reg: r, Out: v}, ir.ConstI{Width: width, Value: 16, Out: w}, ir.Alu{Kind: ir.Compare, LHS: v, RHS: w, Width: width}})
				flag = ir.ZF
			}
			body = append(body, []ir.Op{ir.CondBranch{Flag: flag, TakeIf: 0}})
			f := ir.RoutineFlow{ComposedScalars: true, Blocks: []ir.FlowBlock{
				{PC: 1, M: m, X: x, Instructions: body, Exit: ir.FlowExit{Edges: []ir.FlowEdge{{Kind: ir.FlowNext, Target: 1, PC: 2, M: m, X: x}, {Kind: ir.FlowTaken, Target: 0, PC: 1, M: m, X: x}}}},
				{PC: 2, M: m, X: x},
			}}
			p := f.CountedLoopAt(0)
			if p == nil {
				t.Fatalf("loop mx=%d step=%d", mx, step)
			}
			name := c.CountedLoopHelper(p, 0x818010)
			if name == "" {
				t.Fatal("no loop helper")
			}
			fmt.Fprintf(&checks, "check(%s,%d,%d);\n", name, mx, step)
		}
	}
	compileLocality(t, c, checkedCPU+`
static void check(int(*fn)(CpuState*),unsigned mx,int step){
    static uint8 ram[0x20000],want[0x20000];
    for(int i=0;i<7;i++){
        for(unsigned k=0;k<sizeof ram;k++)ram[k]=k*37+17;
        memcpy(want,ram,sizeof want);
        unsigned mask=(mx&1)?255:65535;
        CpuState s={0},gold;
        s.ram=ram;s.m_flag=mx>>1;s.x_flag=mx&1;s.D=0x21;s.A=0x6900;s.P=0x5a;s._flag_V=1;
        s.X=step>0?0:15;
        if(i==1)s.D=0x1ff1;
        if(i==2)s.emulation=1;
        if(i==3)s.x_flag^=1;
        if(i==4)s.X=step>0?(step==2?1:17):mask;
        if(i==5)s.X=step>0?16:0;
        if(i==6)s.X=step>0?14:1;
        g_sr_current_guest_block=0;
        memcpy(&gold,&s,sizeof gold);
        int result=fn(&s);
        if((i>=1&&i<=4) || (i==5 && step>0)){
            assert(!result && !g_sr_current_guest_block);
        }else {
            assert(result && g_sr_current_guest_block==0x818010);
            do {
                gold.A=0x6900|want[gold.D+gold.X];
                want[gold.D+gold.X+1]=gold.A;
                gold.X=(gold.X+step)&mask;
                gold._flag_N=gold.X>mask/2;gold._flag_Z=gold.X==0;
            }while(step>0?gold.X!=16:!gold._flag_N);
            if(step>0){gold._flag_C=1;gold._flag_N=0;gold._flag_Z=1;}
        }
        assert(!memcmp(&s,&gold,sizeof s));
        assert(!memcmp(ram,want,sizeof ram));
    }
}
int main(void){`+checks.String()+`return 0;}
`, false)
}

func TestCountedFillMachineState(t *testing.T) {
	c := NewCompactCatalog()
	c.Semantic.Loops = true
	var checks strings.Builder
	for _, x := range []uint8{0, 1} {
		for _, d := range []int{-2, -1, 1, 2} {
			index := ir.X
			v := ir.Value{ID: 1}
			width := max(d, -d)
			var value ir.Op = ir.ReadReg{Reg: ir.A, Out: v}
			if width == 2 {
				value = ir.ConstI{Width: 2, Value: 0x8787, Out: v}
			}
			body := [][]ir.Op{
				{value, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Offset: 7, Index: &index}, Width: width, Src: v}},
				{ir.IncReg{Reg: index, Delta: d}},
				{ir.IncReg{Reg: ir.Y, Delta: -1}},
				{ir.CondBranch{Flag: ir.ZF}},
			}
			f := ir.RoutineFlow{ComposedScalars: true, Blocks: []ir.FlowBlock{
				{PC: 1, X: x, Instructions: body, Exit: ir.FlowExit{Edges: []ir.FlowEdge{{Kind: ir.FlowNext, Target: 1, PC: 2, X: x}, {Kind: ir.FlowTaken, Target: 0, PC: 1, X: x}}}},
				{PC: 2, X: x},
			}}
			p := f.CountedLoopAt(0)
			if p == nil || p.Fill == nil {
				t.Fatalf("failed to prove fill %d", d)
			}
			name := c.CountedLoopHelper(p, 1)
			fmt.Fprintf(&checks, "check(%s,%d,%d);\n", name, x, d)
			if width == 2 {
				body[0][0] = ir.ConstI{Width: 2, Value: 0x87ff, Out: v}
				if q := f.CountedLoopAt(0); q == nil || q.Fill != nil {
					t.Fatal("unequal bytes became a fill")
				}
			}
		}
	}
	compileLocality(t, c, checkedCPU+`
static void check(int(*fn)(CpuState*),int x,int d) {
    static uint8 ram[0x20000],want[0x20000];
    const unsigned mask=x?255:65535;
    for(int i=0;i<5;i++){
        memset(ram,0,sizeof ram);memset(want,0,sizeof want);
        CpuState s={0},gold;s.ram=ram;s.x_flag=x;s.D=0x10;s.A=0x59ff;s.Y=32;s.X=64;
        s._flag_C=s._flag_N=1;
        if(i==1)s.X=d<0?0:mask;
        if(i==2)s.D=0x1fe0;
        if(i==3)s.Y=0;
        if(i==4){s.X=d<0?0:mask;s.Y=1;}
        memcpy(&gold,&s,sizeof gold);
        int ok=fn(&s);
        if(i==0 || (i==4 && (x || d<0))){
            assert(ok);
            do {
                unsigned addr=gold.D+gold.X+7;
                if(d==1 || d==-1)want[addr]=gold.A;
                else want[addr]=want[addr+1]=0x87;
                gold.X=(gold.X+d)&mask;
            }while(--gold.Y);
            gold._flag_N=0;gold._flag_Z=1;
        }else assert(!ok);
        assert(!memcmp(&gold,&s,sizeof s));
        assert(!memcmp(want,ram,sizeof ram));
    }
}
int main(void){`+checks.String()+`return 0;}
`, false)
}

func TestChainJoinedExecution(t *testing.T) {
	for _, threaded := range []bool{false, true} {
		for _, narrow := range []bool{false, true} {
			c := NewCompactCatalog()
			c.PackedFlow = true
			c.PackedNarrow = narrow
			c.PackedFastCount = 1
			c.PackedSecondaryCalls = true
			c.PackedRunPairs = true
			c.LayoutPackedRecords = true
			c.NativeSpans = 4
			part := func(pc uint32, reg ir.Reg) string {
				f := ir.RoutineFlow{Blocks: []ir.FlowBlock{
					{PC: pc, Instructions: [][]ir.Op{{ir.CondBranch{Flag: ir.ZF, TakeIf: 1}}}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{{Target: 1}, {Target: 2}}}},
					{PC: pc + 1, Exit: ir.FlowExit{Edges: []ir.FlowEdge{{Target: 2}}}}, {PC: pc + 2},
				}}
				op, ok := c.BuildCompactRunOp([]ir.Op{ir.IncReg{Reg: reg, Delta: 1}})
				if !ok {
					t.Fatal("record")
				}
				extra, ok := c.BuildCompactRunOp([]ir.Op{ir.IncReg{Reg: ir.A, Delta: 1}})
				if !ok {
					t.Fatal("second record")
				}
				line, ok := c.PackedGraph(f, ir.PackedPath{Nodes: []int{0, 1}, Exit: 2}, [][]CompactRunOp{{op}, {extra}})
				if !ok {
					t.Fatal("path")
				}
				return line
			}
			first, second := part(10, ir.X), part(20, ir.Y)
			joined, ok := c.JoinPacked(first, second, 10, 20)
			if !ok {
				t.Fatal("join")
			}
			if _, ok := c.JoinPacked(first, second, 10, 21); ok {
				t.Fatal("rewrote wrong entry")
			}
			if _, ok := c.JoinPacked(first+" hook();", second, 10, 20); ok {
				t.Fatal("lost hook")
			}
			compileLocality(t, c, `
#include <assert.h>
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/trace.h"
static unsigned n, events[8];
#define cpu_trace_block(cpu,pc) (events[n++]=(pc))
#define WatchdogCheck() (events[n++]=0)
#include "compact_v2.c"
int main(void){
    for(unsigned i=0;i<4;i++){
        CpuState state={0}, *cpu=&state;
        cpu->X=(i&1)?65535:0;cpu->Y=(i&2)?65535:0;
        n=0;`+joined+`
        unsigned j=0;
        assert(events[j++]==10 && events[j++]==0);
        if(!(i&1))assert(events[j++]==11 && events[j++]==0);
        assert(events[j++]==20 && events[j++]==0);
        if(!(i&2))assert(events[j++]==21 && events[j++]==0);
        assert(n==j && cpu->X==!(i&1) && cpu->Y==!(i&2) && cpu->A==(!(i&1)+!(i&2)));
        n=0;cpu->Y=65535;`+second+`
        assert(cpu->Y==0 && n==2 && events[0]==20);
    }
    return 0;
}
`, threaded)
		}
	}
}

func TestChainOwnerIntersection(t *testing.T) {
	f := ir.RoutineFlow{Blocks: []ir.FlowBlock{{PC: 1}, {PC: 2}}}
	for _, reverse := range []bool{false, true} {
		c := NewCompactCatalog()
		if reverse {
			c.ObserveChains(f, nil)
		}
		c.ObserveChains(f, map[int]int{0: 1})
		if !reverse {
			c.ObserveChains(f, nil)
		}
		if len(c.PrivateOwners()) != 0 {
			t.Fatal("consumed another owner's public entry")
		}
	}
}

func TestChainNativeObserver(t *testing.T) {
	c := NewCompactCatalog()
	ctx := Context{Compact: c}
	a, b := []ir.Op{ir.IncReg{Reg: ir.X, Delta: 1}}, []ir.Op{ir.IncReg{Reg: ir.Y, Delta: -1}}
	first, ok1 := ctx.CompactInstruction(a)
	second, ok2 := ctx.CompactInstruction(b)
	if !ok1 || !ok2 {
		t.Fatal("native instructions")
	}
	if _, ok := c.JoinNative(first, second, b, a, 0x1234); ok {
		t.Fatal("accepted wrong body")
	}
	line, ok := c.JoinNative(first, second, a, b, 0x1234)
	if !ok {
		t.Fatal("native join")
	}
	compileLocality(t, c, `
#include <assert.h>
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/trace.h"
static unsigned n;
#define cpu_trace_block(c,pc) do {assert((pc)==0x1234 && (c)->X==0 && (c)->Y==0 && (c)->_flag_Z && n==0);n++;}while(0)
#define WatchdogCheck() do {assert(n==1);n++;}while(0)
#include "compact_v2.c"
int main(void){
    for(unsigned x=0;x<2;x++) {
        CpuState state={0},*cpu=&state;
        n=0;state.X=x?255:65535;state.x_flag=x;
        `+line+`
        assert(state.X==0 && state.Y==(x?255:65535) && !state._flag_Z && state._flag_N && n==2);
    }
    return 0;
}
`, false)
}

func TestChainPreserveRepeatedPackedBodies(t *testing.T) {
	f := ir.RoutineFlow{Blocks: []ir.FlowBlock{{PC: 1}, {PC: 2}}}
	for _, native := range []bool{false, true} {
		hot := map[uint32]struct{}{3: {}}
		if native {
			hot[1] = struct{}{}
			hot[2] = struct{}{}
		}
		c := NewProfiledCompactCatalog(hot)
		links := map[int]int{0: 1}
		c.ObserveChains(f, links)
		if len(c.PrivateOwners()) != 1 {
			t.Fatal("lost a private tail")
		}
		c.ObserveChains(f, links)
		c.ChainOwners = c.PrivateOwners()
		if c.PrivateContinuation(f.Blocks[0], f.Blocks[1]) != native {
			t.Fatal("packed duplication or missed native helper sharing")
		}
	}
}
