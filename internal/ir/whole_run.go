package ir

import (
	"sort"
	"strconv"
	"strings"
)

// RunRecord describes one already-lowered instruction. Ops has normalized
// operands. Layout identifies the producer's exact slot order and encoding.
type RunRecord struct {
	Ops    []Op
	Layout string
	Args   []Binding
}

// RunCandidate is the complete straight-line sequence between native
// control-flow boundaries. References counts surviving direct callers.
type RunCandidate struct {
	Records    []RunRecord
	References int
	InLoop     bool
}

// WholeRun binds each flattened operand to either a constant (Slot = -1)
// or one of up to three varying arguments, besides the CPU pointer.
type WholeRun struct {
	Runs       []int
	Bindings   []Binding
	Parameters []int // representative flattened operand per argument
}

// Stack operations carry both width hints from decoding. Only one can
// affect a given register. Ignore irrelevant hints before grouping so
// the last width variant to intern a sequence cannot change its score.
func stackWidths(reg Reg, m, x *uint8) (*uint8, *uint8) {
	switch reg {
	case A:
		return m, nil
	case X, Y:
		return nil, x
	default:
		return nil, nil
	}
}

func runShape(r RunCandidate) string {
	var b strings.Builder
	for _, record := range r.Records {
		if record.Layout == "" || len(record.Ops) == 0 {
			return ""
		}
		// Only the packed instruction producer supplies normalized ops.
		// A control-flow record must never be stitched into a direct call.
		ops := CanonicalValues(record.Ops)
		for i, op := range ops {
			switch op := op.(type) {
			case PushReg:
				op.StaticM, op.StaticX = stackWidths(op.Reg, op.StaticM, op.StaticX)
				ops[i] = op
			case PullReg:
				op.StaticM, op.StaticX = stackWidths(op.Reg, op.StaticM, op.StaticX)
				ops[i] = op
			case CondBranch, Goto, IndirectGoto, Call, Return:
				return ""
			}
		}
		b.WriteString(strconv.Itoa(len(record.Layout)))
		b.WriteByte(':')
		b.WriteString(record.Layout)
		b.WriteString(OperationKey(ops))
		for i, arg := range record.Args {
			w := arg.Parameter.Width
			if arg.Parameter.Slot != i || (w != 1 && w != 2 && w != 4) || arg.Value>>(8*w) != 0 {
				return ""
			}
			b.WriteByte(byte(w))
		}
		b.WriteByte(0)
	}
	return b.String()
}

func (r RunCandidate) Arguments() []Binding {
	var args []Binding
	for _, record := range r.Records {
		args = append(args, record.Args...)
	}
	return args
}

// Unify operand columns across the entire group. Two occurrences of the
// same value at one site need not be equal at the remaining sites.
func bindRun(input []RunCandidate, group []int) (WholeRun, bool) {
	columns := make([][]Binding, len(group))
	for i, n := range group {
		columns[i] = input[n].Arguments()
	}
	plan := WholeRun{Runs: group}
	for i, arg := range columns[0] {
		slot := -1
		for _, args := range columns[1:] {
			if args[i].Value != arg.Value {
				slot = len(plan.Parameters)
				break
			}
		}
		if slot >= 0 {
		candidate:
			for k, p := range plan.Parameters {
				if columns[0][p].Parameter.Width != arg.Parameter.Width {
					continue
				}
				for _, args := range columns {
					if args[i].Value != args[p].Value {
						continue candidate
					}
				}
				slot = k
				break
			}
			if slot == len(plan.Parameters) {
				if slot >= 3 {
					return WholeRun{}, false
				}
				plan.Parameters = append(plan.Parameters, i)
			}
		}
		arg.Parameter.Slot = slot
		plan.Bindings = append(plan.Bindings, arg)
	}
	return plan, true
}

// SelectWholeRuns never moves effects between records. It removes both
// the entry and stop, so short runs can be profitable too. Prioritize
// reuse, counting a caller in a local loop twice as a static heuristic.
// The input order breaks ties and must be stable across emit workers.
func SelectWholeRuns(input []RunCandidate, budget int) []WholeRun {
	if budget <= 0 {
		return nil
	}
	type match struct {
		runs        []int
		uses, score int
	}
	byShape := map[string]*match{}
	var order []*match
	for i, r := range input {
		if len(r.Records) == 0 || len(r.Records) > 24 || r.References < 1 {
			continue
		}
		key := runShape(r)
		if key == "" {
			continue
		}
		m := byShape[key]
		if m == nil {
			m = &match{}
			byShape[key] = m
			order = append(order, m)
		}
		m.runs = append(m.runs, i)
		m.uses += r.References
		m.score += r.References
		if r.InLoop {
			m.score += r.References
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := order[i], order[j]
		if a.score != b.score {
			return a.score > b.score
		}
		return len(input[a.runs[0]].Records) < len(input[b.runs[0]].Records)
	})
	var out []WholeRun
	for _, m := range order {
		if m.uses < 2 {
			continue
		}
		if plan, ok := bindRun(input, m.runs); ok {
			out = append(out, plan)
			if len(out) == budget {
				break
			}
		}
	}
	return out
}
