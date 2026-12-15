package ir_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
)

type instructionCase struct {
	name string
	m, x uint8
	ops  []ir.Op
}

func decodeCase(t *testing.T, opcode byte, operand uint32, m, x uint8, id int) instructionCase {
	t.Helper()
	data := []byte{opcode, byte(operand), byte(operand >> 8), byte(operand >> 16)}
	ins, err := cpu65816.Decode(data, 0, 0x8000, 0x80, m, x)
	if err != nil {
		t.Fatal(err)
	}
	// Decode uses the widths to size operands. DecodeFunction attaches
	// the live decode key before lowering (internal/decoder/decoder.go).
	ins.M, ins.X = m, x
	body := lowering.Lower(ins, func() ir.Value { id++; return ir.Value{ID: id} })
	if len(body) == 0 {
		t.Fatalf("no lowering for %02x", opcode)
	}
	if _, noop := body[0].(ir.Nop); noop && ins.Mnemonic != "NOP" && ins.Mnemonic != "WDM" {
		t.Fatalf("silent NOP for %02x %s", opcode, ins.Mnemonic)
	}
	if opcode == 0xa9 || opcode == 0xa2 {
		flag := m
		if opcode == 0xa2 {
			flag = x
		}
		immediate, ok := body[0].(ir.ConstI)
		if !ok || immediate.Width != 2-int(flag) || int(ins.Length) != immediate.Width+1 {
			t.Fatalf("wrong width for %02X M%dX%d", opcode, m, x)
		}
	}
	return instructionCase{fmt.Sprintf("%02X %-3s %s", opcode, ins.Mnemonic, ins.Mode), m, x, body}
}

func cases(t *testing.T, m, x uint8) []instructionCase {
	var all []instructionCase
	for n := 0; n < 256; n++ {
		for _, v := range []uint32{0x7e0024, 0x802100, 0x81ffff} {
			s := decodeCase(t, byte(n), v, m, x, 0)
			s.name = fmt.Sprintf("%s/%06X", s.name, v)
			all = append(all, s)
		}
	}
	// These operations are created by transforms or by a backend. They may
	// never appear in a test of the opcode table alone.
	width := 2 - int(m)
	a, b := ir.Value{ID: 1}, ir.Value{ID: 2}
	add := func(name string, ops ...ir.Op) { all = append(all, instructionCase{"+" + name, m, x, ops}) }
	add("push", ir.ReadReg{Reg: ir.A, Out: a}, ir.Push{Width: width, Src: a})
	add("pull", ir.Pull{Out: a, Width: width}, ir.WriteReg{Reg: ir.A, Width: width, Src: a})
	add("parameter", ir.ReadParameter{Parameter: ir.Parameter{Width: width}, Out: a}, ir.WriteReg{Reg: ir.A, Src: a})
	add("WRAM read", ir.Read{Seg: ir.SegRef{Kind: ir.WorkRAM, Offset: 0x10120}, Width: width, Out: a}, ir.WriteReg{Reg: ir.A, Width: width, Src: a})
	add("WRAM write", ir.ReadReg{Reg: ir.A, Out: a}, ir.Write{Seg: ir.SegRef{Kind: ir.WorkRAM, Offset: 0x10120}, Width: width, Src: a})
	add("observed load", ir.Read{Seg: ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x4210}, Width: 1, SitePC: 0x808000, Out: a}, ir.SetNZ{Width: 1, Src: a})
	port := ir.SegRef{Kind: ir.AbsoluteBank, Offset: 0x6000}
	add("projection read", ir.DSP1ProjectionRead{Read: ir.Read{Seg: port, Width: 2, Out: b}}, ir.WriteReg{Reg: ir.A, Width: 2, Src: b})
	var payload []ir.Op
	for i, w := range []int{1, 2, 2, 2} {
		v := ir.Value{ID: i + 1}
		payload = append(payload, ir.ReadReg{Reg: ir.A, Out: v}, ir.Write{Seg: port, Width: w, Src: v})
	}
	add("projection", ir.DSP1Projection{Ops: payload})
	for _, op := range []byte{0x0a, 0x4a, 0xe8, 0xc8, 0x1a} {
		first := decodeCase(t, op, 0, m, x, 0)
		second := decodeCase(t, op, 0, m, x, 10)
		out := ir.TuneBlock([][]ir.Op{first.ops, second.ops})
		if len(out) != 1 {
			t.Fatalf("expected register fusion in %s", first.name)
		}
		add("composed "+first.name, out[0].Ops...)
	}
	load := decodeCase(t, 0xa9, 0x12, m, x, 0).ops
	logic := decodeCase(t, 0x29, 0x34, m, x, 10).ops
	for _, ins := range [][]ir.Op{load, logic} {
		for i, op := range ins {
			if w, ok := op.(ir.WriteReg); ok {
				w.Width = width
				ins[i] = w
			}
		}
	}
	fused, kind := ir.FuseSemantic(load, logic)
	if kind == "" {
		t.Fatal("expected load and logic fusion")
	}
	add("load and logic", fused...)
	paired, kind, _ := ir.SemanticPair(load, logic)
	if kind == "" {
		t.Fatal("expected load and logic pair")
	}
	add("semantic pair", paired...)
	return all
}

const columns = "EPHTDWCLSQABFXMNGR"

// Exercise both the all-or-nothing and speculative entry rules. A store
// before a possible restart is never a legal speculative prefix.
func checkGraphPrefix(t *testing.T, name string, ops []ir.Op, m, x uint8, leaf bool) (bool, bool) {
	t.Helper()
	ret := ir.Return{}
	f := ir.RoutineFlow{ComposedScalars: true, Blocks: []ir.FlowBlock{
		{M: m, X: x, Instructions: [][]ir.Op{ops, {ir.CondBranch{Flag: ir.C, TakeIf: 1}}}, Exit: ir.FlowExit{Edges: []ir.FlowEdge{
			{Target: 1, PC: 1, M: m, X: x, Kind: ir.FlowNext}, {Target: 2, PC: 2, M: m, X: x, Kind: ir.FlowTaken},
		}}},
		{PC: 1, M: m, X: x, Instructions: [][]ir.Op{{ret}}, Exit: ir.FlowExit{Frame: ir.CallerFrame, Return: &ret}},
		{PC: 2, M: m, X: x, Instructions: [][]ir.Op{{ret}}, Exit: ir.FlowExit{Frame: ir.CallerFrame, Return: &ret}},
	}}
	full := f.SummarizeCalls(false)
	f.Blocks[2].Exit.Opaque = true
	part := f.SummarizeCalls(true)
	if (full != nil) != leaf || (part != nil) != (full != nil && full.Memory.Writes == 0) {
		t.Fatalf("%s inconsistent graph admission (leaf=%t graph=%t restart=%t)", name, leaf, full != nil, part != nil)
	}
	return full != nil, part != nil
}

type result struct{ key, ops, bits string }

func checkScalarEmission(t *testing.T, name string, g ir.AuditChecks, ops []ir.Op, m, x uint8) {
	t.Helper()
	if g.Decision {
		if _, err := codegen.DecisionInstruction(ops, m, x, "miss"); err != nil {
			t.Fatalf("%s accepted by decision proof but rejected by backend: %v", name, err)
		}
	}
	if g.WRAM {
		if _, err := codegen.WRAMInstruction(ops, m, x); err != nil {
			t.Fatalf("%s accepted by WRAM proof but rejected by backend: %v", name, err)
		}
	}
}

func (q instructionCase) check(t *testing.T) result {
	t.Helper()
	name := fmt.Sprintf("%s M%dX%d", q.name, q.m, q.x)
	c := codegen.NewContext()
	c.CurrentName = "audit"
	c.CurrentSite = 0x808000
	c.Compact = codegen.NewCompactCatalog()
	var kinds []string
	payload := true
	for _, op := range q.ops {
		kinds = append(kinds, reflect.TypeOf(op).Name())
		if _, err := codegen.EmitOperation(c, op); err != nil {
			t.Fatalf("%s failed emission (%T): %v", name, op, err)
		}
		payload = payload && ir.ProjectionPayloadSafe(op)
	}
	ops := q.ops
	before := ir.OperationKey(ops)
	_, packed := c.Compact.BuildCompactRunOp(ops)
	_, helper := c.CompactInstruction(ops)
	_, bind := ir.BindTemplate(ops)
	g := ir.AuditInstruction(ops, q.m, q.x)
	span := ir.NativeSpanStep("audit", ops) != nil
	_, _, address := ir.PackedAddress(ops)
	eligibleLeaf := auditLeaf([][]ir.Op{ops}, q.m, q.x)
	checkScalarEmission(t, name, g, ops, q.m, q.x)
	if eligibleLeaf && (!g.WRAM || !g.Local || !g.Commit) {
		t.Fatalf("%s lacks required leaf effects", name)
	}
	if g.Decision && !g.WRAM {
		t.Fatalf("%s read-only decision rejected by WRAM proof", name)
	}
	if g.WRAM && !g.Commit {
		t.Fatalf("%s lacks required continuation effects", name)
	}
	if span && !packed {
		t.Fatalf("%s native span cannot enter a packed run", name)
	}
	pair := false
	for _, r := range []ir.Reg{ir.A, ir.X, ir.Y} {
		first := []ir.Op{ir.IncReg{Reg: r, Delta: 1}}
		use := []ir.Op{ir.ReadReg{Reg: r, Out: ir.Value{ID: 404}}, ir.WriteReg{Reg: ir.A, Src: ir.Value{ID: 404}}}
		for _, p := range [][2][]ir.Op{{first, ops}, {ops, use}} {
			body, key, _ := ir.SemanticPair(p[0], p[1])
			if key != "" {
				pair = true
				if _, ok := c.Compact.BuildCompactRunOp(body); !ok {
					t.Fatalf("%s pair rejected by packed backend", name)
				}
			}
		}
	}
	// A short read, instruction, read window through the actual guarded proof.
	read := func(id int) []ir.Op {
		return []ir.Op{ir.Read{Seg: ir.SegRef{Kind: ir.Direct, Offset: 16}, Width: 1, Out: ir.Value{ID: id}}}
	}
	v := ir.Value{ID: 602}
	window := [][]ir.Op{read(601), ops, append(read(v.ID), ir.WriteReg{Reg: ir.A, Width: 1, Src: v})}
	_, n, _ := ir.GuardedForward(window)
	if n > 0 {
		if _, k := c.Compact.GuardedForward(window, q.m, q.x); k != n {
			t.Fatalf("%s forwarding proof/emit mismatch", name)
		}
	}
	if before != ir.OperationKey(ops) {
		t.Fatalf("modified input in %s", name)
	}
	full, partial := checkGraphPrefix(t, name, ops, q.m, q.x, eligibleLeaf)
	bits := []byte(columns)
	checks := []bool{true, packed, helper, bind, g.Decision, g.WRAM, g.Commit, g.Local, span, eligibleLeaf, address, pair, n > 0, payload, g.Width, g.NZ, full, partial}
	if len(bits) != len(checks) {
		t.Fatal("update column legend")
	}
	for i, ok := range checks {
		if !ok {
			bits[i] = '-'
		}
	}
	return result{name, strings.Join(kinds, "+"), string(bits)}
}

func TestOperationCoverage(t *testing.T) {
	var data []result
	for m := uint8(0); m < 2; m++ {
		for x := uint8(0); x < 2; x++ {
			for _, s := range cases(t, m, x) {
				data = append(data, s.check(t))
			}
		}
	}
	t.Logf("Checked %d instruction forms", len(data))
	snapshot(t, data)
}

// Unknown operations must fail closed both at optimization boundaries and at
// the fallback emitter. A comment is valid only for a recognized placeholder.
func TestUnknownOperationBoundaries(t *testing.T) {
	type futureOperation struct{}
	unknown := futureOperation{}
	ops := []ir.Op{unknown}
	checkGraphPrefix(t, "unknown", ops, 0, 0, false)
	if _, ok := ir.MemoryInstruction(ops, 0, 0); ok {
		t.Error("unknown operation passed a memory loop proof")
	}
	if _, ok := ir.TraversalInstruction(ops, 0, 0); ok || ir.LookupInstruction(ops) {
		t.Error("unknown operation passed a region proof")
	}
	c := codegen.NewContext()
	c.Compact = codegen.NewCompactCatalog()
	if g := ir.AuditInstruction(ops, 0, 0); g != (ir.AuditChecks{}) {
		t.Errorf("unknown operation carried facts: %+v", g)
	}
	if _, ok := ir.BindTemplate(ops); ok {
		t.Error("unknown operation entered a template")
	}
	if ir.NativeSpanStep("unknown", ops) != nil {
		t.Error("unknown operation entered a native span")
	}
	if ir.ProjectionPayloadSafe(unknown) {
		t.Error("unknown operation entered a DSP transaction")
	}
	if _, ok := c.CompactInstruction(ops); ok {
		t.Error("unknown operation entered a compact helper")
	}
	for _, bad := range []ir.Op{
		nil, unknown, ir.Alu{Kind: "future", Width: 2}, ir.Alu{Kind: ir.And, Width: 2},
		ir.Shift{Kind: "future", Width: 1}, ir.ShiftRun{Kind: ir.ROR, Width: 1, Count: 2},
		ir.PushReg{Reg: "future"}, ir.PullReg{Reg: "future"},
		ir.PushEffectiveAddress{Seg: ir.SegRef{Kind: "future"}}, ir.BlockMove{Direction: "future"},
	} {
		if lines, err := codegen.EmitOperation(c, bad); err == nil || len(lines) != 0 {
			t.Errorf("silently emitted unsupported %+v: %v", bad, lines)
		}
		if _, ok := c.Compact.BuildCompactRunOp([]ir.Op{bad}); ok {
			t.Errorf("packed unsupported %+v", bad)
		}
	}
	if _, err := codegen.EmitBlock(c, ir.Block{Ops: ops}, ""); err == nil || !strings.Contains(err.Error(), "futureOperation") {
		t.Fatalf("missing operation name in block error: %v", err)
	}
}

// Keep the default signatures stable. Exercise the opt-in contract on
// the very same lowered and fused inputs in all four width combinations.
func TestProofCoverage(t *testing.T) {
	var total, templates, leaves, rmw int
	for m := uint8(0); m < 2; m++ {
		for x := uint8(0); x < 2; x++ {
			for _, q := range cases(t, m, x) {
				total++
				old := ir.OperationKey(q.ops)
				_, base := ir.BindTemplate(q.ops)
				tmpl, extended := ir.BindProofTemplate(q.ops)
				if base && !extended {
					t.Fatal("lost template", q.name)
				}
				if extended && !base {
					templates++
					ops, _ := ir.CollapseComposedRegionState(tmpl.Ops)
					for _, op := range ops {
						if _, err := codegen.EmitOperation(codegen.NewContext(), op); err != nil {
							t.Fatal(q.name, err)
						}
					}
				}
				ret := ir.Return{}
				f := ir.RoutineFlow{ComposedScalars: true, Blocks: []ir.FlowBlock{{M: m, X: x, Instructions: [][]ir.Op{q.ops, {ret}}, Exit: ir.FlowExit{Frame: ir.CallerFrame, Return: &ret}}}}
				before, after := f.SummarizeCalls(false), f.CallProofFlow().SummarizeCalls(false)
				if before != nil && after == nil {
					t.Fatal("lost leaf", q.name)
				}
				if after != nil && before == nil {
					leaves++
					if after.Graph != nil && after.StatePlan() == nil {
						t.Fatal("no commit plan", q.name)
					}
				}
				r := ir.PlanProofLocals([][]ir.Op{q.ops, {ir.IncReg{Reg: ir.A, Delta: 1}}}, false)
				if len(r[0].Ops) == 1 && r[0].Ops[0].RMW {
					rmw++
					if _, ok := codegen.NewCompactCatalog().BuildCompactRunOp(q.ops); !ok {
						t.Fatal("unpackable RMW", q.name)
					}
				}
				if ir.OperationKey(q.ops) != old {
					t.Fatal("mutated fallback", q.name)
				}
			}
		}
	}
	t.Logf("%d instruction forms, %d additional templates, %d additional single-instruction leaves, %d packed RMW forms", total, templates, leaves, rmw)
	if templates == 0 || leaves == 0 || rmw == 0 {
		t.Fatal("missing proof class")
	}
}
