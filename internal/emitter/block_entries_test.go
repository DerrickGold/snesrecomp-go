package emitter

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestBlockEntryLoweringWitness(t *testing.T) {
	a, b := decoder.DecodeKey{PC: 0x018100}, decoder.DecodeKey{PC: 0x018102}
	order := []decoder.DecodeKey{a, b}
	f := ir.RoutineFlow{Blocks: []ir.FlowBlock{
		{PC: a.PC, Instructions: [][]ir.Op{{ir.IncReg{Reg: ir.A, Delta: 1}}}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{{Kind: ir.FlowNext, PC: b.PC, Target: 1}}}},
		{PC: b.PC},
	}}
	transfer := "goto " + label(b) + "; /* implicit fall-through */"
	regular := "sr_compact_op_123(cpu);"
	for _, tc := range []struct {
		body          []string
		blocked, want bool
	}{
		{[]string{regular, transfer}, false, true},
		{[]string{regular, transfer}, true, false},
		{[]string{regular, "hook();", transfer}, false, false},
		{[]string{regular, transfer + " hook();"}, false, false},
		{[]string{regular, "goto other;"}, false, false},
		{nil, false, false},
	} {
		lines := map[decoder.DecodeKey][]string{a: tc.body}
		skip, byKey := planBlockEntries(f, order, lines, []bool{tc.blocked, false})
		if skip[0] != tc.want || byKey[a] != tc.want || byKey[b] || skip[1] {
			t.Errorf("witness %+v got %v %v", tc, skip, byKey)
		}
	}
}

func TestBlockEntrySharedOwners(t *testing.T) {
	c := codegen.NewCompactCatalog()
	c.Semantic.Entries = true
	k := decoder.DecodeKey{PC: 0x008020}
	other := k
	other.M = 1
	op, ok := c.BuildCompactRunOp([]ir.Op{ir.IncReg{Reg: ir.X, Delta: 1}})
	if !ok {
		t.Fatal("missing op")
	}
	line := c.CompactRun([]codegen.CompactRunOp{op, op}, &k.PC)
	for _, s := range []string{"goto next;", line} {
		lines := map[decoder.DecodeKey][]string{k: {s}, other: {s}}
		order := []decoder.DecodeKey{k, other}
		heads := collectEntryHeads(c, order, lines, map[decoder.DecodeKey]bool{k: true})
		native := &intersectionOwner{entryHeads: heads}
		pinned := &intersectionOwner{}
		fragment := heads[label(k)].before + "    next();\n"
		one := &intersectionBlock{owner: native, body: fragment, label: label(k)}
		two := &intersectionBlock{owner: pinned, body: fragment, label: label(k)}
		for _, sites := range [][]*intersectionBlock{{one, two}, {two, one}} {
			node := intersectionNode{sites: sites}
			if node.entryFragment() != fragment {
				t.Fatal("ambiguous owner lost marker")
			}
		}
		pinned.entryHeads = heads
		node := intersectionNode{sites: []*intersectionBlock{one, two}}
		plain := node.entryFragment()
		if plain == fragment || !strings.HasSuffix(plain, "    next();\n") {
			t.Fatal("failed to remove shared marker")
		}
		if s == line && !strings.Contains(plain, "sr_compact_run(cpu, ") {
			t.Fatal("lost packed operation")
		}
		src := "RecompReturn Test_M0X0(CpuState *cpu) {\n  " + label(k) + ":\n" + fragment + "  " + label(other) + ":\n" + fragment + "}\n"
		r := &FunctionResult{Source: src, entryHeads: heads}
		files := map[string]string{"bank.c": src}
		ElideBlockEntries([]*FunctionResult{r}, files)
		if files["bank.c"] != strings.Replace(src, fragment, plain, 1) {
			t.Fatalf("bad private entries: %s", files["bank.c"])
		}
		files["bank.c"] = strings.Replace(src, fragment, "    hook();\n"+fragment, 1)
		before := files["bank.c"]
		ElideBlockEntries([]*FunctionResult{r}, files)
		if files["bank.c"] != before {
			t.Fatal("rewrote instrumentation")
		}
	}
}
