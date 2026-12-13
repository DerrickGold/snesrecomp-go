package emitter

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func wramExample(m, x uint8, sub bool) (ir.RoutineFlow, []decoder.DecodeKey, map[decoder.DecodeKey][]string) {
	f, k, l := decisionExample(m, x)
	w := 2 - int(m)
	a, b, c := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.Value{ID: 3}
	ix, iy := ir.X, ir.Y
	mem := func(offset uint32) ir.SegRef { return ir.SegRef{Kind: ir.Direct, Index: &ix, Offset: offset} }
	write := func(seg ir.SegRef) []ir.Op {
		return []ir.Op{ir.ReadReg{Reg: ir.A, Out: a}, ir.Write{Seg: seg, Src: a, Width: w}}
	}
	kind := ir.Add
	if sub {
		kind = ir.Sub
	}
	f.Blocks[0].Instructions = [][]ir.Op{
		{ir.Read{Out: a, Width: w, Seg: mem(0)}, ir.WriteReg{Reg: ir.A, Src: a}, ir.SetNZ{Src: a, Width: w}},
		{ir.ReadReg{Reg: ir.A, Out: a}, ir.ConstI{Width: w, Out: b, Value: 11}, ir.Alu{Kind: kind, LHS: a, RHS: b, Width: w, Out: &c}, ir.WriteReg{Reg: ir.A, Src: c}},
		write(mem(1)), {ir.IncReg{Reg: ir.X, Delta: 1}}, write(mem(0)),
	}
	f.Blocks[0].Exit.Edges = f.Blocks[0].Exit.Edges[:1]
	f.Blocks[1].Instructions = [][]ir.Op{
		write(ir.SegRef{Kind: ir.WorkRAM, Index: &iy, Offset: 0x10000}),
		{ir.IncMem{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: &iy, Offset: 0x80}, Width: w, Delta: 1}},
		{ir.IncReg{Reg: ir.Y, Delta: -1}},
		{ir.CondBranch{Flag: ir.ZF, TakeIf: 0}},
	}
	f.Blocks[1].Exit.Edges[1] = ir.FlowEdge{Kind: ir.FlowTaken, Target: 0, PC: k[0].PC, M: m, X: x}
	l[k[0]] = []string{l[k[0]][0], "goto " + label(k[1]) + "; /* implicit fall-through */"}
	l[k[1]][1] = "if (cpu->_flag_Z == 0) { goto " + label(k[0]) + "; }"
	return f, k, l
}

func TestWRAMRegionRejectsPoll(t *testing.T) {
	f, k, l := wramExample(0, 0, false)
	if len(planWRAMRegions(f, k, l, nil, true)) == 0 {
		t.Fatal("missing loop")
	}
	l[k[1]][1] = "if (cpu->_flag_Z == 0) { cpu_poll_wait(cpu); goto " + label(k[0]) + "; }"
	if len(planWRAMRegions(f, k, l, nil, true)) != 0 ||
		len(planCheckedRegions(f, k, l, nil, f.LocalContinuations(), true)) != 0 {
		t.Fatal("bypassed wait at a back edge")
	}
}

func TestWRAMRegionNative(t *testing.T) {
	t.Run("legacy", func(t *testing.T) { checkWRAMRegionNative(t, false) })
	t.Run("continuations", func(t *testing.T) { checkWRAMRegionNative(t, true) })
}

func checkWRAMRegionNative(t *testing.T, continuations bool) {
	if testing.Short() {
		t.Skip("native conformance")
	}
	cmake, err := exec.LookPath("cmake")
	if err != nil {
		t.Skip("needs CMake")
	}
	src, err := os.ReadFile("testdata/wram_region.c")
	if err != nil {
		t.Fatal(err)
	}
	var code strings.Builder
	var names []string
	// Exercise both the original instructions and the output of
	// register fusion, including a cancelling pair that still sets NZ.
	deltas := []int{1, 2, -4, 8, 0}
	for i := 0; i < len(deltas)*16; i++ {
		f, k, l := wramExample(uint8(i>>1&1), uint8(i&1), i&4 != 0)
		f.Blocks[0].Instructions[3] = []ir.Op{ir.IncReg{Reg: ir.X, Delta: deltas[i>>4]}}
		p := planWRAMRegions(f, k, l, nil, i&8 != 0)[k[0]]
		if continuations {
			p = planCheckedRegions(f, k, l, nil, f.LocalContinuations(), i&8 != 0)[k[0]]
			if len(p.commit) != 2 {
				t.Fatal("missing continuation proof")
			}
		}
		if len(p.steps) != 2 || p.iterate != (i&8 != 0) {
			t.Fatalf("wrong proof for mode %d", i)
		}
		name := fmt.Sprintf("region%d", i)
		names = append(names, name)
		fmt.Fprintf(&code, "static int %s(CpuState *cpu) {\n%s    return 0;\n", name, decisionPrefix(p))
		for j, key := range k[:3] {
			fmt.Fprintf(&code, "%s: return %d;\n", label(key), j)
		}
		code.WriteString("}\n")
	}
	fmt.Fprintf(&code, "static int (*regions[])(CpuState *) = {%s};\n", strings.Join(names, ","))
	runNativeContract(t, cmake, map[string]string{
		"regions.inc": code.String(), "fixture.c": string(src),
		"CMakeLists.txt": `cmake_minimum_required(VERSION 3.20)
project(WRAMFixture LANGUAGES C)
add_executable(wram_fixture fixture.c)
target_include_directories(wram_fixture PRIVATE "${SNESRECOMP_RUNTIME_ROOT}/include")
target_compile_definitions(wram_fixture PRIVATE SNESRECOMP_FAST_BUS=2
    SNESRECOMP_COMPACT_SHIPPING=1 SNESRECOMP_TRACE=0 SNESRECOMP_COUNT_WATCHDOG_HEADERS=0
    SNESRECOMP_BLOCK_TRACE_MODE=2 SNESRECOMP_TRACE_RECORDER=0)
`}, "wram_fixture")
}

func TestWRAMRegionExplicitJump(t *testing.T) {
	f, k, l := wramExample(1, 1, false)
	root := &f.Blocks[0]
	root.Instructions = append(root.Instructions, []ir.Op{ir.Goto{}})
	root.Exit.Edges[0].Kind = ir.FlowJump
	l[k[0]][1] = "goto " + label(k[1]) + ";"
	for _, iterate := range []bool{false, true} {
		p := planWRAMRegions(f, k, l, nil, iterate)[k[0]]
		if len(p.steps) != 2 || p.iterate != iterate || p.memory[0].Body != 5 {
			t.Fatalf("jump proof: %+v", p)
		}
		body := decisionPrefix(p)
		if !strings.Contains(body, "goto "+label(k[1])+";") || strings.Contains(body, "--remaining") != iterate {
			t.Fatal("lost mid-region fallback or changed iteration policy")
		}
	}
	for _, target := range []string{"goto " + label(k[2]) + ";", "cpu_poll_wait(cpu); goto " + label(k[1]) + ";"} {
		l[k[0]][1] = target
		if len(planWRAMRegions(f, k, l, nil, true)) != 0 {
			t.Fatalf("accepted modified jump: %s", target)
		}
	}
}
