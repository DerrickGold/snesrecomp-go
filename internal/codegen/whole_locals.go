package codegen

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

var wholeFields = []ir.Reg{ir.A, ir.X, ir.Y, ir.P, ir.N, ir.ZF, ir.C, ir.V}

// Only redirect field accesses of operations certified by the IR planner.
// The live M/X and decimal bits are read directly. Called helpers always
// receive a real CpuState, never a pointer into the scalar scratch space.
var localFields = func() *strings.Replacer {
	var pairs []string
	for _, r := range wholeFields {
		pairs = append(pairs, regName(r), localField(r))
	}
	return strings.NewReplacer(pairs...)
}()

func localField(r ir.Reg) string { return "local." + strings.TrimPrefix(regName(r), "cpu->") }

func copyLocalFields(mask ir.ContinuationState, flush bool) []string {
	var lines []string
	for _, r := range wholeFields {
		if mask.Has(r) {
			dst, src := localField(r), regName(r)
			if flush {
				dst, src = src, dst
			}
			lines = append(lines, dst+" = "+src+";")
		}
	}
	return lines
}

func wholeLocalBody(op CompactRunOp, rec ir.WholeLocalRecord) (string, bool) {
	var lines []string
	slot := 0
	for i, raw := range ir.CanonicalValues(op.typed) {
		step := rec.Ops[i]
		template, args, ok := compactOperation(raw, true)
		if !ok {
			return "", false
		}
		var part []string
		var err error
		switch v := template.(type) {
		case ir.IncMem:
			if !step.RMW {
				return "", false
			}
			part, err = emitIncMem(v)
		case ir.Read, ir.Write:
			// Keep bus calls and proven WRAM accessors in instruction order.
			part, err = EmitOperation(nil, v)
		case ir.Alu:
			if step.SharedALU {
				part = packedALUCall(v)
			} else {
				part, err = spanOperation(v)
			}
		default:
			part, err = spanOperation(v)
		}
		if err != nil {
			return "", false
		}
		body := strings.Join(part, "\n")
		if step.RMW {
			// Keep both bus expressions (including dynamic index reads) on
			// the real CPU. Only redirect the post-write flag assignments.
			body = strings.NewReplacer(regName(ir.N), localField(ir.N), regName(ir.ZF), localField(ir.ZF)).Replace(body)
		} else if !step.Bus && !step.SharedALU {
			body = localFields.Replace(body)
		}
		for _, arg := range args {
			if slot >= len(op.args) || !strings.Contains(body, arg.token) {
				return "", false
			}
			body = strings.ReplaceAll(body, arg.token, fmt.Sprintf("_operand%d", slot))
			slot++
		}
		lines = append(lines, copyLocalFields(step.Flush, true)...)
		lines = append(lines, copyLocalFields(step.Load, false)...)
		lines = append(lines, body)
	}
	lines = append(lines, copyLocalFields(rec.Commit, true)...)
	return strings.Join(lines, "\n"), slot == len(op.args)
}

// Materialize the complete helper before emitting any of it. If a slot
// cannot be represented, keep all the original scoped records together.
func wholeLocalBodies(run compactRun, shareALU bool) []string {
	return plannedLocalBodies(run, shareALU, false)
}

func plannedLocalBodies(run compactRun, shareALU, proofs bool) []string {
	plan := ir.PlanWholeLocals
	if proofs {
		plan = ir.PlanProofLocals
	}
	input := make([][]ir.Op, len(run.ops))
	for i, op := range run.ops {
		input[i] = op.typed
	}
	var bodies []string
	for i, rec := range plan(input, shareALU) {
		if len(rec.Ops) == 0 {
			continue
		}
		body, ok := wholeLocalBody(run.ops[i], rec)
		if !ok {
			return nil
		}
		if bodies == nil {
			bodies = make([]string, len(run.ops))
		}
		bodies[i] = body
	}
	return bodies
}
