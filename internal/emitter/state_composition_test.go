package emitter

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func stateFixture(pc uint32, blocks ...[][]ir.Op) (*cfg.Graph, map[decoder.DecodeKey][]instructionIR) {
	g := &cfg.Graph{Blocks: map[decoder.DecodeKey]*cfg.Block{}}
	l := map[decoder.DecodeKey][]instructionIR{}
	for i, ops := range blocks {
		k := decoder.DecodeKey{PC: pc}
		b := &cfg.Block{Entry: k}
		if i > 0 {
			g.Blocks[g.Order[i-1]].Successors = []decoder.DecodeKey{k}
		} else {
			g.Entry = k
		}
		g.Order = append(g.Order, k)
		g.Blocks[k] = b
		for _, ins := range ops {
			d := &decoder.DecodedInstruction{Key: decoder.DecodeKey{PC: pc}, Instruction: &cpu65816.Instruction{Address: pc}}
			b.Instructions = append(b.Instructions, d)
			l[k] = append(l[k], instructionIR{decoded: d, ops: ins})
			pc++
		}
	}
	return g, l
}

func stateCatalog(packed bool) *codegen.CompactCatalog {
	c := codegen.NewCompactCatalog()
	if packed {
		c = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{})
	}
	c.Semantic = codegen.SemanticOptions{Live: true, GraphState: true, Profit: true, Boundaries: true}
	return c
}

func TestCombinedStateKeepsErasedFallthrough(t *testing.T) {
	v := ir.Value{ID: 1}
	set := func(r ir.Reg) []ir.Op {
		return []ir.Op{ir.ConstI{Value: 1, Width: 2, Out: v}, ir.WriteReg{Reg: r, Width: 2, Src: v}}
	}
	copyReg := func(a, b ir.Reg) []ir.Op {
		return []ir.Op{ir.ReadReg{Reg: a, Out: v}, ir.WriteReg{Reg: b, Width: 2, Src: v}}
	}
	for _, packed := range []bool{false, true} {
		for _, barrier := range []bool{false, true} {
			g, l := stateFixture(0x8000, [][]ir.Op{set(ir.X)}, [][]ir.Op{copyReg(ir.X, ir.Y)}, [][]ir.Op{copyReg(ir.Y, ir.A)}, [][]ir.Op{set(ir.X), set(ir.Y), set(ir.A), {ir.Return{}}})
			c := stateCatalog(packed)
			before := operationCount(l)
			f := lowerFlow(g.Order, g, l, nil)
			facts := applyState(c, f, g.Order, l, []bool{false, barrier, false, false}, true)
			expected := 2
			if barrier {
				expected = 0
			}
			if got := c.PassCounts(); got["live"] != 1 || got["graph-state"] != expected || operationCount(l) != before-2*(1+expected) {
				t.Fatalf("packed=%t barrier=%t: %v, %d operations", packed, barrier, got, operationCount(l))
			}
			for i, k := range g.Order[:3] {
				if _, ok := l[k]; !ok || (facts[i].Erased == 1) != (i == 2 || !barrier) {
					t.Fatalf("lost label or crossed barrier %v: %+v", k, facts)
				}
			}
		}
	}
}

func TestRepriceExposedStatePair(t *testing.T) {
	// Dropping the dead N/Z update changes the typed key of the pair.
	v, w := ir.Value{ID: 1}, ir.Value{ID: 2}
	a := []ir.Op{ir.ConstI{Value: 7, Width: 2, Out: v}, ir.WriteReg{Reg: ir.A, Width: 2, Src: v}, ir.SetNZ{Src: v, Width: 2}}
	b := []ir.Op{ir.ReadReg{Reg: ir.A, Out: w}, ir.WriteReg{Reg: ir.X, Width: 2, Src: w}, ir.SetNZ{Src: w, Width: 2}}
	body := [][]ir.Op{a, b, {ir.Return{}}}
	_, old, _ := ir.StatePair(a, b)
	_, next, _ := ir.StatePair(a[:2], b)
	if next == "" || old == next {
		t.Fatalf("fixture did not expose a new pair %q %q", old, next)
	}
	for _, packed := range []bool{false, true} {
		discovery := stateCatalog(packed)
		var inputs []*FunctionResult
		for i := uint32(0); i < 32; i++ {
			g, l := stateFixture(0x8000+i*4, body)
			p := capturePatterns(g.Order, l, nil, true)
			p.blocked = []bool{false}
			inputs = append(inputs, &FunctionResult{patterns: p, CFG: g})
			applyState(discovery, lowerFlow(g.Order, g, l, nil), g.Order, l, p.blocked, true)
		}
		if discovery.SelectPatterns()[next] {
			t.Fatal("discovery already used the rewritten pair")
		}
		selected, rounds := discovery.ResolvePatterns(func(trial *codegen.CompactCatalog) {
			for _, r := range inputs {
				r.RecountPatterns(trial)
			}
		})
		if rounds < 2 || !selected[next] || selected[old] {
			t.Fatalf("stale selection after %d rounds: %v", rounds, selected)
		}
		c := stateCatalog(packed)
		c.SemanticLibrary = selected
		g, l := stateFixture(0x8000, body)
		applyState(c, lowerFlow(g.Order, g, l, nil), g.Order, l, []bool{false}, true)
		if operationCount(l) != 5 || len(l[g.Entry]) != 2 || c.PassCounts()["live"] != 1 {
			t.Fatalf("packed=%t: %v %+v", packed, c.SemanticCounts(), l[g.Entry])
		}
		name := "STATE_PAIR_NATIVE"
		if packed {
			name = "STATE_PAIR_PACKABLE"
		}
		if c.SemanticCounts()[name] != 1 {
			t.Fatal(c.SemanticCounts())
		}
	}
}
