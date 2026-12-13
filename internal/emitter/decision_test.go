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

func decisionExample(m, x uint8) (ir.RoutineFlow, []decoder.DecodeKey, map[decoder.DecodeKey][]string) {
	var keys []decoder.DecodeKey
	f := ir.RoutineFlow{}
	for i := 0; i < 5; i++ {
		pc := 0x808000 + uint32(i*16)
		keys = append(keys, decoder.DecodeKey{PC: pc, M: m, X: x})
		f.Blocks = append(f.Blocks, ir.FlowBlock{PC: pc, M: m, X: x})
	}
	idx := ir.X
	a, b := ir.Value{ID: 1}, ir.Value{ID: 2}
	w := 2 - int(m)
	f.Blocks[0].Instructions = [][]ir.Op{
		{ir.Read{Out: a, Width: 2 - int(x), Seg: ir.SegRef{Kind: ir.Direct, Offset: 4}}, ir.WriteReg{Reg: ir.X, Src: a}, ir.SetNZ{Src: a, Width: 2 - int(x)}},
		{ir.CondBranch{Flag: ir.ZF, TakeIf: 1}},
	}
	f.Blocks[1].Instructions = [][]ir.Op{
		{ir.Read{Out: a, Width: w, Seg: ir.SegRef{Kind: ir.AbsoluteBank, Index: &idx, Offset: 3}}, ir.WriteReg{Reg: ir.A, Src: a}, ir.SetNZ{Src: a, Width: w}},
		{ir.ReadReg{Reg: ir.A, Out: a}, ir.ConstI{Width: w, Out: b, Value: 117}, ir.Alu{Kind: ir.Compare, LHS: a, RHS: b, Width: w}},
		{ir.CondBranch{Flag: ir.C, TakeIf: 1}},
	}
	lines := make(map[decoder.DecodeKey][]string)
	for i := 0; i < 2; i++ {
		b := &f.Blocks[i]
		edge := func(n int, kind ir.EdgeKind) ir.FlowEdge {
			return ir.FlowEdge{Target: n, PC: keys[n].PC, M: m, X: x, Kind: kind}
		}
		b.Exit.Edges = []ir.FlowEdge{edge(i+1, ir.FlowNext), edge(i+3, ir.FlowTaken)}
		br := b.Instructions[len(b.Instructions)-1][0].(ir.CondBranch)
		lines[keys[i]] = []string{"sr_compact_run_block(cpu, data, 1);",
			fmt.Sprintf("if (%s == 1) { goto %s; }", flagExpression(br.Flag), label(keys[i+3])),
			"goto " + label(keys[i+1]) + "; /* fall-through */"}
	}
	return f, keys, lines
}

func TestDecisionProofAfterSharing(t *testing.T) {
	f, k, lines := decisionExample(0, 0)
	plans := planDecisions(f, k, lines)
	p := plans[k[0]]
	if len(p.steps) != 2 {
		t.Fatal("missing decision")
	}
	original := lines[k[0]][0]
	lines[k[0]][0] += " hook();"
	if len(planDecisions(f, k, lines)) != 0 {
		t.Fatal("appended hook was bypassed")
	}
	lines[k[0]][0] = original
	lines[k[1]][1] = "if (cpu->_flag_C == 1) { wait(); goto " + label(k[4]) + "; }"
	if len(planDecisions(f, k, lines)) != 0 {
		t.Fatal("wait was bypassed")
	}
	nodes := []*intersectionNode{{owners: "ab"}, {owners: "ab"}}
	for i := 0; i < 2; i++ {
		o := &intersectionOwner{blocks: map[string]*intersectionBlock{}, decisions: plans}
		for j, key := range k {
			b := &intersectionBlock{owner: o, key: key}
			o.blocks[label(key)] = b
			if j < 2 {
				b.body = p.steps[j].fallback
				b.group = nodes[j]
				nodes[j].sites = append(nodes[j].sites, b)
			}
		}
	}
	var stats IntersectionStats
	chooseDecisions(nodes, 1, nil, &stats)
	inside := map[*intersectionNode]bool{nodes[0]: true}
	if nodes[0].decisionInside(inside) != "" {
		t.Fatal("partial helper")
	}
	inside[nodes[1]] = true
	if nodes[0].decisionInside(inside) == "" {
		t.Fatal("complete helper")
	}
	nodes[1].sites[1].body += "hook();\n"
	if members, _ := verifiedDecision(nodes[0]); members != nil {
		t.Fatal("modified owner")
	}
}

func TestDecisionNative(t *testing.T) {
	for _, trim := range []bool{false, true} {
		t.Run(fmt.Sprintf("trim=%t", trim), func(t *testing.T) {
			t.Run("read_only", func(t *testing.T) { checkDecisionNative(t, false, trim) })
			t.Run("local_continuations", func(t *testing.T) { checkDecisionNative(t, true, trim) })
		})
	}
}

func checkDecisionNative(t *testing.T, continuations, trim bool) {
	if testing.Short() {
		t.Skip("native conformance")
	}
	cmake, err := exec.LookPath("cmake")
	if err != nil {
		t.Skip("needs CMake")
	}
	fixture, err := os.ReadFile("testdata/decision.c")
	if err != nil {
		t.Fatal(err)
	}
	firstExit := 2
	if continuations {
		fixture = append([]byte("#define TEST_LOCAL_CONTINUATIONS 1\n"), fixture...)
		firstExit = 1
	}
	var generated strings.Builder
	for m := range uint8(2) {
		for x := range uint8(2) {
			f, k, lines := decisionExample(m, x)
			plan := planDecisions(f, k, lines)[k[0]]
			if continuations {
				plan = planCheckedRegions(f, k, lines, nil, f.LocalContinuations(), true)[k[0]]
				if len(plan.commit) != 2 {
					t.Fatal("missing continuation state")
				}
			}
			plan.trim = trim
			if len(plan.steps) != 2 {
				t.Fatal("fixture was not eligible")
			}
			fmt.Fprintf(&generated, "static int graph%d%d(CpuState *cpu) {\n%s    return 0;\n", m, x, decisionPrefix(plan))
			for j := firstExit; j < 5; j++ {
				fmt.Fprintf(&generated, "%s: return %d;\n", label(k[j]), j)
			}
			generated.WriteString("}\n")
		}
	}
	runNativeContract(t, cmake, map[string]string{
		"graphs.inc": generated.String(), "fixture.c": string(fixture),
		"CMakeLists.txt": `cmake_minimum_required(VERSION 3.20)
project(DecisionFixture LANGUAGES C)
add_executable(decision_fixture fixture.c)
target_include_directories(decision_fixture PRIVATE "${SNESRECOMP_RUNTIME_ROOT}/include")
target_compile_definitions(decision_fixture PRIVATE SNESRECOMP_FAST_BUS=2
    SNESRECOMP_COMPACT_SHIPPING=1 SNESRECOMP_TRACE=0 SNESRECOMP_COUNT_WATCHDOG_HEADERS=0
    SNESRECOMP_BLOCK_TRACE_MODE=2 SNESRECOMP_TRACE_RECORDER=0)
`}, "decision_fixture")
}

func TestPrivateDecisionBudget(t *testing.T) {
	f, k, lines := decisionExample(1, 0)
	plans := planDecisions(f, k, lines)
	p := plans[k[0]]
	var roots []*intersectionNode
	for _, file := range []string{"early", "later"} {
		o := &intersectionOwner{file: file, blocks: map[string]*intersectionBlock{}, decisions: plans}
		for i, key := range k {
			b := &intersectionBlock{owner: o, key: key}
			o.blocks[label(key)] = b
			if i < 2 {
				b.body = p.steps[i].fallback
				b.group = &intersectionNode{sites: []*intersectionBlock{b}}
				if i == 0 {
					roots = append(roots, b.group)
				}
			}
		}
	}
	var stats IntersectionStats
	edits := map[string][]compactEdit{}
	chooseDecisions(roots, 0, edits, &stats)
	if len(edits) != 0 {
		t.Fatal("default budget emitted a shortcut")
	}
	chooseDecisions(roots, 1, edits, &stats)
	if stats.NativeDecisions != 1 || stats.DecisionCandidates != 2 || len(edits) != 1 || len(edits["early"]) != 1 {
		t.Fatalf("unstable tie or budget: %+v", stats)
	}
	edit := edits["early"][0]
	if edit.begin != edit.end || !strings.Contains(edit.text, "_reject: ;") {
		t.Fatal("private shortcut replaced the original landing or fallback")
	}
}
