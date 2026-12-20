package codegen

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func compileLocality(t *testing.T, c *CompactCatalog, program string, threaded bool) {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	files := map[string]string{"fixture.c": program}
	h, src := c.SourcesWithRunSites(nil, nil, files)
	program = files["fixture.c"]
	dir := t.TempDir()
	for name, data := range map[string]string{"compact_v2.h": h, "compact_v2.c": src, "test.c": program} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(dir, "test")
	mode := 0
	if threaded {
		mode = 1
	}
	if out, err := exec.CommandContext(t.Context(), cc, "-O2", "-std=c11", "-I../../runtime/include",
		fmt.Sprintf("-DSNESRECOMP_COMPACT_THREADED_RUN=%d", mode), "-DSNESRECOMP_COMPACT_SHIPPING=1", "-DSNESRECOMP_FAST_BUS=0",
		filepath.Join(dir, "test.c"), "-o", exe).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if out, err := exec.CommandContext(t.Context(), exe).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
}

func TestPackedGraphExecution(t *testing.T) {
	for mode := range 12 {
		narrow, threaded, tagged := mode&1 != 0, mode&2 != 0, mode >= 4
		{
			c := NewCompactCatalog()
			events := "1,0,3,0,1,0,2,0,3,0"
			if tagged {
				// Only the blocks entered by the stream: the literal head
				// at the call site is decorated with the final C text.
				events = "1,0,0x83000003,0,0x81000001,0,2,0,0x83000003,0"
				if mode >= 8 {
					// X wraps to zero for the first entry into block 3, then
					// increments past the threshold on the second entry.
					events = "1,0,0x03000003,0,0x01000001,0,2,0,0x83000003,0"
					c.LinkedGuards = map[uint32]ir.ClockGuard{1: {Inputs: ir.ClockDB}, 3: {Inputs: ir.ClockD | ir.ClockX, Limit: 0}}
				}
				c.LinkedTags = func(source string, linked []uint32) map[uint32]uint8 {
					if !strings.Contains(source, "compact_v2.h") || !slices.Equal(linked, []uint32{1, 2, 3}) {
						t.Errorf("linked blocks %v", linked)
					}
					return map[uint32]uint8{1: 0x81, 3: 0x83}
				}
			}
			c.PackedFlow = true
			c.PackedNarrow = narrow
			c.PackedRunPairs = true
			c.PackedSecondaryCalls = true
			c.PackedFastCount = 1
			c.LayoutPackedRecords = true
			c.NativeSpans = 4
			f := ir.RoutineFlow{Blocks: make([]ir.FlowBlock, 4)}
			body := make([][]CompactRunOp, 4)
			for i, reg := range []ir.Reg{ir.X, ir.Y, ir.A} {
				b := &f.Blocks[i]
				b.PC = uint32(i + 1)
				b.Instructions = [][]ir.Op{{ir.IncReg{Reg: reg, Delta: 1}}}
				op, ok := c.BuildCompactRunOp(b.Instructions[0])
				if !ok {
					t.Fatal("record rejected")
				}
				body[i] = []CompactRunOp{op}
				b.Exit.Edges = []ir.FlowEdge{{Target: i + 1}}
			}
			f.Blocks[0].Instructions = append(f.Blocks[0].Instructions, []ir.Op{ir.CondBranch{Flag: ir.ZF, TakeIf: 1}})
			f.Blocks[0].Exit.Edges = append(f.Blocks[0].Exit.Edges, ir.FlowEdge{Target: 2})
			f.Blocks[2].Instructions = append(f.Blocks[2].Instructions, []ir.Op{ir.CondBranch{Flag: ir.ZF, TakeIf: 0}})
			f.Blocks[2].Exit.Edges = append(f.Blocks[2].Exit.Edges, ir.FlowEdge{Target: 0})
			call, ok := c.PackedGraph(f, ir.PackedPath{Nodes: []int{0, 1, 2}, Exit: 3}, body)
			if !ok {
				t.Fatal("no graph")
			}
			compileLocality(t, c, `
#include <stdlib.h>
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/trace.h"
static unsigned i, events[]={`+events+`};
static void record(unsigned x){if(i>=10 || events[i++]!=x)abort();}
#define cpu_trace_block(cpu,pc) record(pc)
#define cpu_trace_block_clocked(cpu,token) record(token)
#define WatchdogCheck() record(0)
#include "compact_v2.c"
int main(void){
  CpuState state={0}, *cpu=&state;
  cpu->A=0xfffe;cpu->X=0xffff;
  `+call+`
  return !(i==10 && cpu->X==1 && cpu->A==0 && cpu->Y==1 && cpu->_flag_Z==1);
}
`, threaded)
		}
	}
}

func TestPackedEdgeRelocation(t *testing.T) {
	// Absolute stream offsets differ from step indices. Model a span
	// prefix in the payload, a wide handler and a short back edge.
	ops := []CompactRunOp{
		{key: "wide", relative: true, args: []compactRunArg{{2, 3}}},
		{key: "body"},
		{key: "short", relative: true, args: []compactRunArg{{2, 0}}},
	}
	data := []byte{255, 0x23, 1, 0, 0, 1, 2, 3, 4, 6, 0, 0, 0}
	relocateEdges(data, ops, []int{0, 5, 9, 12}, map[string]uint32{"wide": 291, "short": 6}, map[string][]int{"wide": {2}, "short": {2}}, 2)
	if string(data) != string([]byte{255, 0x23, 1, 7, 128, 1, 2, 3, 4, 6, 244, 127, 0}) {
		t.Fatalf("%v", data)
	}
}
