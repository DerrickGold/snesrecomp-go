package codegen

import (
	"fmt"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Compare the original native instructions against the real packed
// interpreter with the transformed records, through both branch arms.
func TestStatePackedExecution(t *testing.T) {
	for _, threaded := range []bool{false, true} {
		c := NewCompactCatalog()
		c.PackedFastCount = 1
		c.PackedSecondaryCalls = true
		c.PackedFamilies = true
		c.Semantic.Live = true
		var funcs, cases strings.Builder
		for width := 1; width <= 2; width++ {
			lhs, rhs := ir.Value{ID: 1}, ir.Value{ID: 2}
			for _, flag := range []ir.Reg{ir.C, ir.N, ir.ZF} {
				compare := []ir.Op{ir.ReadReg{Reg: ir.A, Out: lhs}, ir.ConstI{Value: 0x81, Width: width, Out: rhs},
					ir.Alu{Kind: ir.Compare, Width: width, LHS: lhs, RHS: rhs}}
				body0 := []ir.Op{ir.IncReg{Reg: ir.X, Delta: 1}}
				body1 := []ir.Op{ir.IncReg{Reg: ir.Y, Delta: -1}}
				f := ir.RoutineFlow{Blocks: []ir.FlowBlock{
					{Instructions: [][]ir.Op{compare, {ir.CondBranch{Flag: flag, TakeIf: 1}}}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{{Target: 1, PC: 1}, {Target: 2, Kind: ir.FlowTaken, PC: 2}}}},
					{PC: 1, Instructions: [][]ir.Op{body0, {ir.Return{}}}},
					{PC: 2, Instructions: [][]ir.Op{body1, {ir.Return{}}}},
				}}
				change := f.PruneState(nil, false)[0][0]
				if !change.Changed || !change.Cross {
					t.Fatal("no cross-block optimization")
				}
				name := fmt.Sprintf("w%d%s", width, flag)
				for _, native := range []bool{true, false} {
					emit := func(ops []ir.Op) string {
						if native {
							var code []string
							for _, op := range ops {
								part, err := EmitOperation(nil, op)
								if err != nil {
									t.Fatal(err)
								}
								code = append(code, part...)
							}
							return strings.Join(code, "\n")
						}
						r, ok := c.BuildCompactRunOp(ops)
						if !ok {
							t.Fatal("failed to pack state rewrite")
						}
						return c.CompactRun([]CompactRunOp{r}, nil)
					}
					cmp := compare
					if !native {
						cmp = change.Ops
					}
					fmt.Fprintf(&funcs, "static void %s_%t(CpuState *cpu) {\n%s\nif(%s){%s}else{%s}\n}\n", name, native, emit(cmp), regName(flag), emit(body1), emit(body0))
				}
				fmt.Fprintf(&cases, "{CpuState a=orig,b=orig;%s_true(&a); %s_false(&b);assert(!memcmp(&a,&b,sizeof a));}\n", name, name)
			}
		}
		compileLocality(t, c, `
#include <assert.h>
#include <stdlib.h>
#include <string.h>
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/trace.h"
#include "compact_v2.c"
`+funcs.String()+`
int main(void){
  for(unsigned mx=0;mx<4;mx++) for(unsigned v=0;v<=65535;v++){
    CpuState orig={0};
    orig.A=v;orig.X=v^0xa55a;orig.Y=v+1;orig.P=(uint8)v;
    orig._flag_N=v&1;orig._flag_Z=(v>>1)&1;orig._flag_C=(v>>2)&1;orig._flag_V=(v>>3)&1;
    orig.x_flag=mx&1;orig.m_flag=mx>>1;
    `+cases.String()+`
  }
  return 0;
}
`, threaded)
	}
}

func TestStateDelayedStack(t *testing.T) {
	c := NewCompactCatalog()
	c.Semantic.Boundaries = true
	s := &ir.LeafSummary{Long: true, Graph: &ir.LeafGraph{Partial: true, Nodes: []ir.LeafNode{
		{Branch: &ir.CondBranch{Flag: ir.ZF, TakeIf: 1}, Next: 1, Taken: ir.LeafFallback},
		{PC: 0x818080, Next: ir.LeafReturn},
	}}}
	name := c.leafHelper(s)
	if name == "" {
		t.Fatal("missing fast path")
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
    assert(cpu->ram[509]==0x5a && cpu->ram[510]==0x5a && cpu->ram[511]==0x5a);
    assert(cpu->S==511 && cpu->PB==0x87 && cpu->_flag_Z==1);
    return 21;
}
int main(void){
    uint8 ram[0x2000];memset(ram,0x5a,sizeof ram);
    CpuState state={0};state.ram=ram;state.PB=0x87;state.S=511;
    DispatchEntry route={.pc24=0x818000};
    SrRowCallSite site={&route,0xab01|(1u<<26)};
    state._flag_Z=1;
    assert(`+name+`(&state,511,&site)==21);
    state._flag_Z=0;
    assert(`+name+`(&state,511,&site)==-1);
    assert(ram[509]==4 && ram[510]==0xab && ram[511]==0x87);
    assert(g_sr_current_guest_block==0x818080 && state.host_return_valid);
    return 0;
}`, false)
}

// Combine write suppression and register forwarding in the very same
// handler. The byte case must keep the unmodified high half of A.
func TestStatePackedComposition(t *testing.T) {
	for _, threaded := range []bool{false, true} {
		c := NewCompactCatalog()
		c.Semantic = SemanticOptions{Live: true, Boundaries: true, Profit: true}
		c.PackedFastCount, c.PackedSecondaryCalls, c.ShareNZ = 1, true, true
		var functions, checks strings.Builder
		for w := 1; w <= 2; w++ {
			a, b, v, x := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.Value{ID: 3}, ir.Value{ID: 4}
			before := []ir.Op{ir.ReadReg{Reg: ir.A, Out: a}, ir.ConstI{Value: 0x89, Width: w, Out: b},
				ir.Alu{Kind: ir.Xor, LHS: a, RHS: b, Width: w, Out: &v}, ir.WriteReg{Reg: ir.A, Width: w, Src: v}}
			after := []ir.Op{ir.ReadReg{Reg: ir.A, Out: x}, ir.WriteReg{Reg: ir.Y, Width: w, Src: x}, ir.SetNZ{Width: w, Src: x}}
			f := ir.RoutineFlow{Blocks: []ir.FlowBlock{{Instructions: [][]ir.Op{before, after}}}}
			changes := f.PruneState(nil, true)[0]
			ops, key, _ := ir.StatePair(changes[0].Ops, changes[1].Ops)
			if key == "" || len(ops) != 6 || ops[2].(ir.Alu).Omit != ir.ChangedN|ir.ChangedZ {
				t.Fatal("missing composed rewrite", ops)
			}
			record, ok := c.BuildCompactRunOp(ops)
			if !ok {
				t.Fatal("could not pack composed rewrite")
			}
			fmt.Fprintf(&functions, "static void baseline%d(CpuState *cpu){\n", w)
			for _, op := range append(before, after...) {
				lines, err := EmitOperation(nil, op)
				if err != nil {
					t.Fatal(err)
				}
				functions.WriteString(strings.Join(lines, "\n") + "\n")
			}
			fmt.Fprintf(&functions, "}\nstatic void packed%d(CpuState *cpu){%s}\n", w, c.CompactRun([]CompactRunOp{record}, nil))
			fmt.Fprintf(&checks, "{ CpuState a=orig,b=orig; baseline%d(&a);packed%d(&b);assert(!memcmp(&a,&b,sizeof a)); }\n", w, w)
		}
		compileLocality(t, c, `
#include <assert.h>
#include <stdlib.h>
#include <string.h>
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/trace.h"
#include "compact_v2.c"
`+functions.String()+`
int main(void) {
  for(unsigned mx=0;mx<4;mx++) for(unsigned v=0;v<=65535;v++){
    CpuState orig={0};
    orig.A=v;orig.Y=v^0x5a5a;orig.P=v>>8;
    orig.x_flag=mx&1;orig.m_flag=mx>>1;
    orig._flag_C=v&1;orig._flag_V=(v>>1)&1;
    `+checks.String()+`
  }
  return 0;
}
`, threaded)
	}
}

func TestStatePatternCost(t *testing.T) {
	c := NewCompactCatalog()
	c.Semantic.Profit = true
	for _, kind := range []string{"state", "write"} {
		for j := 0; j < 5; j++ {
			for i := range uint32(24) {
				c.UsePattern(fmt.Sprintf("%s/%d", kind, j), 10, i)
			}
		}
	}
	for i := range uint32(13) {
		c.UsePattern("other", 10, i)
	}
	got := c.SelectPatterns()
	if len(got) != 6 || !got["state/2"] || !got["write/2"] || got["other"] || got["state/3"] || got["write/3"] {
		t.Fatal(got)
	}
}
