package codegen

import (
	"fmt"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestPlacementPackedExecution(t *testing.T) {
	for _, threaded := range []bool{false, true} {
		c := NewCompactCatalog()
		c.PackedFastCount = 2
		c.PackedSecondaryCalls = true
		c.LayoutPackedHandlers = true
		c.LayoutPackedRecords = true
		c.Placement = &PackedPlacement{HandlerSwaps: 1, Preferred: map[uint32]bool{6: true}}
		var calls []string
		for i, reg := range []ir.Reg{ir.A, ir.A, ir.A, ir.X, ir.X, ir.Y} {
			pc := uint32(i + 1)
			op, ok := c.BuildCompactRunOp([]ir.Op{ir.IncReg{Reg: reg, Delta: 1}})
			if !ok {
				t.Fatal("unexpected operand", reg)
			}
			calls = append(calls, c.CompactRun([]CompactRunOp{op}, &pc))
		}
		compileLocality(t, c, `
#include "snesrecomp/game/generated_support.h"
#include "snesrecomp/game/trace.h"
static unsigned trace,checks;
#define cpu_trace_block(cpu,pc) (trace=trace*10+(pc))
#define WatchdogCheck() (++checks)
#include "compact_v2.c"
#if SNESRECOMP_PLACEMENT_SWAPS != 1 || SNESRECOMP_PLACEMENT_REFERENCE_GAIN != -1
#error expected one exchange, preferring Y over X
#endif
int main(void){
    CpuState state={0},*cpu=&state;
    `+strings.Join(calls, "\n")+`
    return !(cpu->A==3 && cpu->X==2 && cpu->Y==1 && trace==123456 && checks==6);
}
`, threaded)
	}
}

func TestPlacementCountsOnlyRemainingShortRecords(t *testing.T) {
	c := NewCompactCatalog()
	c.PackedFastCount = 2
	c.Placement = &PackedPlacement{HandlerSwaps: 1}
	keys := make([]string, 254)
	ids := make(map[string]uint32)
	for i := range keys {
		keys[i] = fmt.Sprint(i)
		ids[keys[i]] = uint32(i + 2)
	}
	run := func(key string) compactRun {
		return compactRun{ops: []CompactRunOp{{key: key, typed: []ir.Op{ir.IncReg{Reg: ir.X, Delta: 1}}}}}
	}
	names := []string{"primary", "native", "secondary", "escape"}
	runs := map[string]compactRun{
		"primary": run("1"), "native": run("2"),
		"secondary": run("252"), "escape": run("253"),
	}
	refs := map[string]int{"primary": 1, "native": 50, "secondary": 2, "escape": 80}
	var h strings.Builder
	c.allocateHandlers(&h, names, keys, runs, ids, refs, []ir.WholeRun{{Runs: []int{1}}})
	if ids["252"] != 3 || ids["1"] != 254 || ids["2"] != 4 || ids["253"] != 255 {
		t.Fatal("unexpected handler allocation", h.String())
	}
	for i, key := range keys {
		if ids[key] != uint32(i+2) {
			t.Fatal("opcode table no longer invertible", i, key)
		}
	}
}

func TestPlacementPreservesEscapingRun(t *testing.T) {
	c := NewCompactCatalog()
	c.WholeRuns = 4
	pc := uint32(0x1234)
	c.Placement = &PackedPlacement{NativeUnits: 1000, Preferred: map[uint32]bool{pc: true}}
	a, b := wholeFixture(t, c, 3, &pc), wholeFixture(t, c, 7, nil)
	name := strings.Split(a, ", ")[1]
	files := map[string]string{"unit": strings.Join([]string{a, a, b, b, "alias = " + name + ";"}, "\n")}
	h, _ := c.SourcesWithRunSites(nil, nil, files)
	if !strings.Contains(h, "WHOLE_SITES 2\n") || strings.Count(files["unit"], a) != 2 || strings.Contains(files["unit"], b) {
		t.Fatal("graph preference must preserve the binding checks", files["unit"])
	}
}
