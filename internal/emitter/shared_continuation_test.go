package emitter

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Two independent increments make accidentally restarting the root on a
// guard miss visible. Each caller has its own labels, including an entry
// straight into the indexed access. Only one owner needs that entry.
func sharedFixture(m, x uint8) *FunctionResult {
	name := fmt.Sprintf("Owner_M%dX%d", m, x)
	base := uint32(0x808000) + uint32(x)*0x400 + uint32(m)*0x800
	var keys []decoder.DecodeKey
	var f ir.RoutineFlow
	for j := 0; j < 5; j++ {
		pc := base + uint32(j)*16
		if j >= 2 {
			pc += uint32(x) * 0x40
		}
		keys = append(keys, decoder.DecodeKey{PC: pc, M: m, X: x})
		f.Blocks = append(f.Blocks, ir.FlowBlock{PC: pc, M: m, X: x})
	}
	graph := &cfg.Graph{Entry: keys[0], Blocks: make(map[decoder.DecodeKey]*cfg.Block)}
	lines := map[decoder.DecodeKey][]string{}
	index := ir.X
	for j, key := range keys {
		graph.Blocks[key] = &cfg.Block{Entry: key}
		if j >= 2 {
			lines[key] = []string{fmt.Sprintf("{ return %du; }", j+int(x)*8)}
			continue
		}
		seg := ir.SegRef{Kind: ir.Direct, Offset: 1}
		flag := ir.ZF
		taken := 3
		if j == 1 {
			seg = ir.SegRef{Kind: ir.AbsoluteBank, Offset: 3, Index: &index}
			flag = ir.N
			if m == 0 {
				taken = 4 // Three exits.
			} else {
				taken = 0 // Two exits and a back edge to the root.
			}
		}
		b := &f.Blocks[j]
		b.Instructions = [][]ir.Op{{ir.IncMem{Seg: seg, Delta: 1, Width: 2 - int(m)}}, {ir.CondBranch{Flag: flag, TakeIf: 1}}}
		b.Exit.Edges = []ir.FlowEdge{{Kind: ir.FlowNext, Target: j + 1, PC: keys[j+1].PC, M: m, X: x}, {Kind: ir.FlowTaken, Target: taken, PC: keys[taken].PC, M: m, X: x}}
		graph.Blocks[key].Successors = []decoder.DecodeKey{keys[j+1], keys[taken]}
		lines[key] = []string{fmt.Sprintf("sr_compact_op_111111111111111111111111(cpu, 0x%02xu);", int(m)*2+j),
			fmt.Sprintf("if (%s == 1) { goto %s; }", flagExpression(flag), label(keys[taken])),
			"goto " + label(keys[j+1]) + "; /* fall-through */"}
	}
	header := "RecompReturn " + name + "(CpuState *cpu) {\n"
	if x != 0 {
		header += "    if (middle) goto " + label(keys[1]) + ";\n"
	}
	src := header + strings.Join(emitDecodedBody(keys, lines), "\n") + "\n}\n"
	return &FunctionResult{CFG: graph, Source: src, sharedPaths: planSharedPaths(f, keys, lines)}
}

func TestSharedContinuationProof(t *testing.T) {
	a, b := sharedFixture(0, 0), sharedFixture(0, 1)
	for _, test := range []struct {
		name   string
		budget int
		text   string
	}{
		{"disabled", 0, b.Source},
		{"changed fallback", 5, strings.Replace(b.Source, "WatchdogCheck();", "WatchdogCheck(); poll();", 1)},
		{"missing exit", 5, strings.Replace(b.Source, "  L_8480_M0X1:", "  lost:", 1)},
		{"extra branch", 5, strings.Replace(b.Source, "  L_8410_M0X1:", "    goto L_8480_M0X1;\n  L_8410_M0X1:", 1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			units := map[string]string{"b.c": test.text, "a.c": a.Source}
			decl, body, stats := ShareNativeContinuations(units, []*FunctionResult{a, b}, test.budget)
			if decl != "" || body != "" || stats.Helpers != 0 || units["a.c"] != a.Source || units["b.c"] != test.text {
				t.Fatalf("accepted invalid pair: %+v", stats)
			}
		})
	}
	build := func(reverse bool) (string, string, SharedPathStats) {
		c, d := sharedFixture(1, 0), sharedFixture(1, 1)
		results := []*FunctionResult{a, b, c, d}
		if reverse {
			results = []*FunctionResult{d, c, b, a}
		}
		units := map[string]string{"b.c": b.Source, "a.c": a.Source, "c.c": c.Source, "d.c": d.Source}
		head, body, stats := ShareNativeContinuations(units, results, 1)
		return head + body, units["a.c"] + units["b.c"] + units["c.c"] + units["d.c"], stats
	}
	code, src, stats := build(false)
	code2, src2, other := build(true)
	if code != code2 || src != src2 || stats != other || stats.Helpers != 1 || stats.Sites != 2 {
		t.Fatalf("selection or budget: %+v %+v", stats, other)
	}
}

func TestSharedContinuationNative(t *testing.T) {
	if testing.Short() {
		t.Skip("native conformance")
	}
	cmake, err := exec.LookPath("cmake")
	if err != nil {
		t.Skip("needs CMake")
	}
	fixture, err := os.ReadFile("testdata/shared_continuation.c")
	if err != nil {
		t.Fatal(err)
	}
	var results []*FunctionResult
	units := map[string]string{}
	var original string
	for m := range uint8(2) {
		for x := range uint8(2) {
			r := sharedFixture(m, x)
			results = append(results, r)
			units[fmt.Sprint(m, x)] = r.Source
			original += strings.Replace(r.Source, "Owner_", "Old_", 1)
		}
	}
	header, body, stats := ShareNativeContinuations(units, results, 4)
	if stats.Helpers != 2 || stats.Sites != 4 || stats.Exits != 5 || stats.ExtraEntries != 2 || stats.Relocated != 2 || stats.Mixed != 2 {
		t.Fatalf("missing paths: %+v", stats)
	}
	code := header + body + original
	for m := range uint8(2) {
		for x := range uint8(2) {
			code += units[fmt.Sprint(m, x)]
		}
	}
	for _, bus := range []string{"1", "2"} {
		t.Run("fast_bus_"+bus, func(t *testing.T) {
			runNativeContract(t, cmake, map[string]string{
				"paths.inc": code, "fixture.c": string(fixture),
				"CMakeLists.txt": `cmake_minimum_required(VERSION 3.20)
project(Paths C)
add_executable(paths fixture.c)
target_include_directories(paths PRIVATE "${SNESRECOMP_RUNTIME_ROOT}/include")
target_compile_definitions(paths PRIVATE SNESRECOMP_FAST_BUS=` + bus + ` SNESRECOMP_COMPACT_SHIPPING=1
    SNESRECOMP_TRACE=0 SNESRECOMP_COUNT_WATCHDOG_HEADERS=0 SNESRECOMP_BLOCK_TRACE_MODE=2
    SNESRECOMP_TRACE_RECORDER=0)
`}, "paths")
		})
	}
}
