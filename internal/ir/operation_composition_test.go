package ir_test

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Compare actual producer outputs with the same consumers on the original
// instructions. Keep two instructions in distinct SSA scopes before fusion.
func auditLeaf(body [][]ir.Op, m, x uint8) bool {
	ret := ir.Return{}
	run := append(slices.Clone(body), []ir.Op{ret})
	f := ir.RoutineFlow{ComposedScalars: true, Blocks: []ir.FlowBlock{{
		M: m, X: x, Instructions: run, Exit: ir.FlowExit{Frame: ir.CallerFrame, Return: &ret},
	}}}
	return f.SummarizeLeaf() != nil
}

func compositionAudit(t *testing.T) string {
	t.Helper()
	totals := map[string]int{}
	for pair := range 4 {
		m, x := uint8(pair>>1), uint8(pair&1)
		var left, right [256][]ir.Op
		for i := range 256 {
			left[i] = decodeCase(t, byte(i), 0x7e0024, m, x, 0).ops
			right[i] = decodeCase(t, byte(i), 0x7e0028, m, x, 32).ops
		}
		for i, a := range left {
			for j, b := range right {
				// Only straight-line scalar producers can merge. Never
				// assume a control transfer permits a subsequent instruction.
				before := [][]ir.Op{a, b}
				var merged []ir.Op
				family := ""
				// Run the real composition pass before testing the semantic
				// passes. A synthetic pair is not an assertion of reachability.
				out := ir.TuneBlock(before)
				if len(out) == 1 {
					merged = out[0].Ops
					family = fmt.Sprintf("%T", merged[0])
				} else {
					before = [][]ir.Op{out[0].Ops, out[1].Ops}
				}
				lhs, rhs := before[0], before[1]
				if family == "" {
					merged, family = ir.FuseSemantic(lhs, rhs)
				}
				if family == "" {
					if body, key, _ := ir.SemanticPair(lhs, rhs); key != "" {
						merged, family = body, "pair"
					}
				}
				if family == "" {
					continue
				}
				totals[family+" produced"]++
				if _, ok := codegen.BuildCompactRunOp(merged); !ok {
					_, first := codegen.BuildCompactRunOp(lhs)
					_, second := codegen.BuildCompactRunOp(rhs)
					if first && second {
						totals[family+" packed loss"]++
					} else {
						totals[family+" already unpackable"]++
					}
				}
				name := fmt.Sprintf("%s %02X/%02X M%dX%d", family, i, j, m, x)
				for _, op := range merged {
					if _, err := codegen.EmitOperation(nil, op); err != nil {
						t.Fatalf("%s missing fallback: %v", name, err)
					}
				}
				if _, ok := ir.BindTemplate(merged); !ok {
					_, first := ir.BindTemplate(lhs)
					_, second := ir.BindTemplate(rhs)
					if first && second {
						totals[family+" template loss"]++
					}
				}
				if auditLeaf(before, m, x) && !auditLeaf([][]ir.Op{merged}, m, x) {
					totals[family+" leaf loss"]++
				}
				if ir.NativeSpanStep("test", lhs, rhs) != nil && ir.NativeSpanStep("test", merged) == nil {
					totals[family+" span loss"]++
				}
				ga, gb, g := ir.AuditInstruction(lhs, m, x), ir.AuditInstruction(rhs, m, x), ir.AuditInstruction(merged, m, x)
				checkScalarEmission(t, name, g, merged, m, x)
				if ga.Local && gb.Local && !g.Local {
					totals[family+" local loss"]++
				}
				decision, memory := ir.AuditBlock(before, m, x)
				if decision && !g.Decision {
					totals[family+" decision loss"]++
				}
				if ga.WRAM && gb.WRAM && !memory {
					totals[family+" require a fresh address proof between instructions"]++
				}
				if memory && !g.WRAM {
					totals[family+" WRAM loss"]++
				}
			}
		}
	}
	var summary strings.Builder
	for _, k := range slices.Sorted(maps.Keys(totals)) {
		fmt.Fprintln(&summary, k, totals[k])
	}
	return summary.String()
}
