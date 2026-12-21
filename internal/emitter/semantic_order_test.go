package emitter

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// A fused load consumes the first mask and hides the three-operation
// window. Search can shorten that window before it hands it to fusion.
func TestSearchBeforeLoadFusion(t *testing.T) {
	c := codegen.NewCompactCatalog()
	c.Semantic.SearchLogic = true
	c.Semantic.Fusion = true
	a, k, v, out := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.Value{ID: 3}, ir.Value{ID: 4}
	var block []instructionIR
	add := func(ops ...ir.Op) {
		d := &decoder.DecodedInstruction{Instruction: &cpu65816.Instruction{Address: 0x8000 + uint32(len(block))}}
		block = append(block, instructionIR{decoded: d, ops: ops})
	}
	add(ir.Read{Seg: ir.SegRef{Kind: ir.WorkRAM}, Width: 1, Out: a}, ir.WriteReg{Reg: ir.A, Src: a})
	for i, kind := range []ir.AluKind{ir.And, ir.Or, ir.Xor} {
		add(ir.ConstI{Width: 1, Value: []uint32{0x33, 0x55, 0x99}[i], Out: k}, ir.ReadReg{Reg: ir.A, Out: v}, ir.Alu{Kind: kind, Width: 1, LHS: v, RHS: k, Out: &out}, ir.WriteReg{Reg: ir.A, Src: out})
	}
	early := optimizeSemanticBlock(c, block)
	late := searchLogicBlock(c, fuseSemanticBlock(c, block))
	if len(early) != 2 || len(late) != 3 {
		t.Fatalf("search first %d, fusion first %d", len(early), len(late))
	}
	if again := optimizeSemanticBlock(c, late); len(again) != 3 {
		t.Fatal("unexpected recovery of hidden window")
	}
	// When a chain exceeds the six-instruction search window a second
	// round can make real progress, then a third round reaches a fixed point.
	long := append(append(append([]instructionIR{}, block[1:]...), block[1:]...), block[1])
	c.Semantic.Fusion = false
	first := optimizeSemanticBlock(c, long)
	second := optimizeSemanticBlock(c, first)
	third := optimizeSemanticBlock(c, second)
	t.Logf("search chain %d -> %d -> %d -> %d", len(long), len(first), len(second), len(third))
	if len(second) >= len(first) || len(third) != len(second) {
		t.Fatal("expected a second opportunity and convergence")
	}
	iter := codegen.NewCompactCatalog()
	iter.Semantic.Rounds = true
	iter.Semantic.SearchLogic = true
	if got := optimizeSemanticBlock(iter, long); len(got) != 1 || iter.SemanticCounts()["SEMANTIC_REVISIT"] != 1 {
		t.Fatalf("missed second round %+v", iter.SemanticCounts())
	}
	iter.Semantic.Fusion = true
	if got := optimizeSemanticBlock(iter, block); len(got) != 2 {
		t.Fatal("losing order selected")
	}
	c.Semantic.Fusion = true
	block[2].decoded.Instruction.DispatchOpen = true
	if got := optimizeSemanticBlock(c, block); len(got) != 3 {
		t.Fatal("crossed dispatch boundary")
	}
}
