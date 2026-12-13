package codegen

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

const entryProgram = `
#include <assert.h>
#define SNESRECOMP_BLOCK_TRACE_MODE 2
#define SNESRECOMP_COUNT_WATCHDOG_HEADERS 0
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/trace.h"
uint32 g_sr_current_guest_block;
#include "compact_v2.c"
`

func TestBlockEntryPackedGraph(t *testing.T) {
	for _, narrow := range []bool{false, true} {
		for _, threaded := range []bool{false, true} {
			c := NewCompactCatalog()
			c.Semantic.Entries = true
			c.PackedFlow = true
			c.PackedNarrow = narrow
			c.PackedRunPairs = true
			c.LayoutPackedRecords = true
			c.PackedSecondaryCalls = true
			c.PackedFastCount = 1
			c.NativeSpans = 4
			f := ir.RoutineFlow{Blocks: make([]ir.FlowBlock, 4)}
			body := make([][]CompactRunOp, 4)
			for i := range f.Blocks {
				f.Blocks[i].PC = uint32(i + 1)
			}
			for i, reg := range []ir.Reg{ir.X, ir.Y, ir.A} {
				b := &f.Blocks[i]
				b.Instructions = [][]ir.Op{{ir.IncReg{Reg: reg, Delta: 1}}}
				op, ok := c.BuildCompactRunOp(b.Instructions[0])
				if !ok {
					t.Fatal("missing operation")
				}
				body[i] = []CompactRunOp{op}
				b.Exit.Edges = []ir.FlowEdge{{Kind: ir.FlowNext, Target: i + 1, PC: uint32(i + 2)}}
			}
			for _, i := range []int{0, 2} {
				b := &f.Blocks[i]
				b.Instructions = append(b.Instructions, []ir.Op{ir.CondBranch{Flag: ir.ZF, TakeIf: 1 - i/2}})
				b.Exit.Edges = append(b.Exit.Edges, ir.FlowEdge{Kind: ir.FlowTaken, Target: 2 - i, PC: uint32(3 - i)})
			}
			skip := f.RedundantEntries([]bool{true, true, false, false})
			if !skip[0] || !skip[1] || skip[2] {
				t.Fatal(skip)
			}
			path := ir.PackedPath{Nodes: []int{0, 1, 2}, Exit: 3}
			head, ok := c.PackedGraphEntries(f, path, body, skip)
			if !ok {
				t.Fatal("missing linked record")
			}
			r, _ := c.blockRun(head, 1)
			marks := 0
			for _, op := range r.ops {
				if strings.Contains(op.body, "sr_compact_run_enter_block") {
					marks++
					if op.relative || op.args[0].value != 3 {
						t.Fatal("stale marker on branch")
					}
				}
			}
			if marks != 1 {
				t.Fatalf("markers %d", marks)
			}
			if _, ok := c.BareRun(head, 2); ok {
				t.Fatal("changed a different PC")
			}
			if _, ok := c.BareRun(head+" hook();", 1); ok {
				t.Fatal("removed a hook")
			}
			tailPC := uint32(12)
			tail := c.CompactRun(body[1], &tailPC)
			joined, ok := c.JoinPackedEntries(tail, head, 12, 1, true)
			if !ok {
				t.Fatal("join")
			}
			bare, ok := c.BareRun(joined, 12)
			if !ok {
				t.Fatal("missing head")
			}
			compileLocality(t, c, entryProgram+`
int main(void){
    CpuState state={0}, *cpu=&state;
    cpu->A=0xfffe;cpu->X=0xffff;
    g_sr_current_guest_block=55;
    `+bare+`
    assert(cpu->X==1 && cpu->A==0 && cpu->Y==2 && cpu->_flag_Z==1);
    assert(g_sr_current_guest_block==3);
    return 0;
}
`, threaded)
		}
	}
}

func TestBlockEntryNativeAndPacked(t *testing.T) {
	for _, whole := range []int{0, 4} {
		c := NewCompactCatalog()
		c.WholeRuns = whole
		ctx := Context{Compact: c}
		a, b := []ir.Op{ir.IncReg{Reg: ir.X, Delta: 1}}, []ir.Op{ir.IncReg{Reg: ir.Y, Delta: -1}}
		first, _ := ctx.CompactInstruction(a)
		second, _ := ctx.CompactInstruction(b)
		op, _ := c.BuildCompactRunOp(a)
		pc := uint32(32)
		line := c.CompactRun([]CompactRunOp{op, op, op}, &pc)
		if _, ok := c.BareRun(line, pc); ok {
			t.Fatal("default path changed")
		}
		c.Semantic.Entries = true
		plain, ok := c.BareRun(line, pc)
		if !ok {
			t.Fatal("bare")
		}
		joined, ok := c.JoinNativeEntries(first, second, a, b, 42, true)
		if !ok {
			t.Fatal("native")
		}
		pinned, ok := c.JoinNativeEntries(first, second, a, b, 42, false)
		if !ok {
			t.Fatal("pinned")
		}
		compileLocality(t, c, entryProgram+`
int main(void){
    for(unsigned x=0;x<2;x++){
        CpuState state={0},*cpu=&state;
        state.X=x?255:65535;state.x_flag=x;
        g_sr_current_guest_block=23;
        `+joined+`
        assert(state.X==0 && state.Y==(x?255:65535) && state._flag_N && g_sr_current_guest_block==23);
        `+plain+`
        assert(state.X==3 && g_sr_current_guest_block==23);
        `+pinned+`
        assert(state.X==4 && state.Y==(x?254:65534) && g_sr_current_guest_block==42);
    }
    return 0;
}
`, false)
	}
}

func TestBlockEntryDiagnosticGuard(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	c := NewCompactCatalog()
	c.Semantic.Entries = true
	var h strings.Builder
	c.writeSemanticCounts(&h)
	for _, opt := range []string{"", "TRACE", "TRACE_RECORDER", "WATCHDOG", "COUNT_WATCHDOG_HEADERS", "BLOCK_TRACE_MODE", "COMPACT_SHIPPING"} {
		input := "#define SNESRECOMP_BLOCK_TRACE_LATEST 2\n#define SNESRECOMP_BLOCK_TRACE_MODE 2\n#define SNESRECOMP_COMPACT_SHIPPING 1\n"
		if opt != "" {
			v := "1"
			if opt == "COMPACT_SHIPPING" {
				v = "0"
			}
			input += "#undef SNESRECOMP_" + opt + "\n#define SNESRECOMP_" + opt + " " + v + "\n"
		}
		cmd := exec.CommandContext(t.Context(), cc, "-x", "c", "-E", "-")
		cmd.Stdin = strings.NewReader(input + h.String())
		out, err := cmd.CombinedOutput()
		if (err != nil) != (opt != "") || err != nil && !strings.Contains(string(out), "Regenerate without semantic entries") {
			t.Fatalf("diagnostics %q: %v %s", opt, err, out)
		}
	}
}

func TestNestedCensus(t *testing.T) {
	missing := func(pc uint32, m uint8) ir.NestedFailure {
		return ir.NestedFailure{Reason: "missing-child", Child: &ir.Call{Target: &pc, EntryM: m}}
	}
	failed := map[Variant]ir.NestedFailure{
		{1, 0, 0}: missing(2, 0), {2, 0, 0}: missing(3, 1), {4, 0, 0}: missing(3, 1), {5, 0, 0}: missing(3, 0),
		{6, 0, 0}: missing(6, 0), {7, 0, 0}: {Reason: "parent-graph"}, {8, 0, 0}: missing(7, 0),
	}
	direct, terminal, unique := NestedCensus(failed, map[Variant]string{{3, 1, 0}: "stack", {7, 0, 0}: "status"})
	if direct["missing-child"] != 6 || terminal["stack"] != 3 || unique["stack"] != 1 || terminal["no-exact-variant"] != 1 || terminal["call-cycle"] != 1 || terminal["parent-status"] != 2 || unique["parent-status"] != 1 {
		t.Fatal(direct, terminal, unique)
	}
}
