package codegen

import (
	"fmt"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"strings"
	"testing"
)

func dependentCopy(slot uint32) [][]ir.Op {
	v := ir.Value{ID: 3}
	return [][]ir.Op{
		{ir.Read{Seg: ir.SegRef{Kind: ir.Direct, Offset: slot}, Width: 2, Out: v}, ir.WriteReg{Reg: ir.A, Src: v, Width: 2}},
		{ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: ir.SegRef{Kind: ir.Direct, Offset: slot + 2}, Src: v, Width: 2}},
	}
}
func TestLateNativeTemplate(t *testing.T) {
	ctx := NewContext()
	c := NewCompactCatalog()
	ctx.Compact = c
	c.Semantic.SemanticCompact = true
	macro := func(slot uint32) (string, bool) {
		template, weight, ok := ir.CompactSequence(dependentCopy(slot))
		if !ok {
			t.Fatal("missed typed copy")
		}
		return ctx.SemanticMacro(template, 2, weight)
	}
	for i := 0; i < 16; i++ {
		macro(uint32(i))
	}
	if len(c.RepeatedMacros()) != 0 {
		t.Fatal("counted same site")
	}
	for i := 0; i < 16; i++ {
		ctx.CurrentSite = 0x8000 + uint32(i)
		macro(uint32(i))
	}
	c.SetMacroSelection(c.RepeatedMacros())
	a, ok := macro(2)
	b, again := macro(8)
	if !ok || !again || a == b || strings.Split(a, "(")[0] != strings.Split(b, "(")[0] {
		t.Fatal(a, b)
	}
	_, src := c.Sources(nil)
	if !strings.Contains(src, "_operand1") || !strings.Contains(src, "_operand0") {
		t.Fatal(src)
	}
}
func TestSemanticPairPricing(t *testing.T) {
	c := NewCompactCatalog()
	c.Semantic.SemanticCompact = true
	var names []string
	runs := map[string]compactRun{}
	for i := 0; i < 128; i++ {
		n := fmt.Sprint(i)
		var ops []CompactRunOp
		for _, ins := range dependentCopy(uint32(i)) {
			op, ok := c.BuildCompactRunOp(ins)
			if !ok {
				t.Fatal(ins)
			}
			ops = append(ops, op)
		}
		names = append(names, n)
		runs[n] = compactRun{ops: ops}
	}
	runs["edge"] = compactRun{ops: append(runs["0"].ops, CompactRunOp{relative: true})}
	names = append(names, "edge")
	result, total := compactSemanticPairs(names, runs)
	if total != 128 || len(result["edge"].ops) != 3 || len(runs["0"].ops) != 2 {
		t.Fatalf("%d", total)
	}
	for _, name := range names[:128] {
		p := result[name].ops[0]
		if p.pair == nil || len(p.args) != 2 || p.args[0] != runs[name].ops[0].args[0] || p.args[1] != runs[name].ops[1].args[0] {
			t.Fatal(name)
		}
	}
	if _, n := compactSemanticPairs(names[:20], runs); n != 0 {
		t.Fatal("unprofitable handler")
	}
}
