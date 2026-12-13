package ir

import (
	"sort"
	"strings"
)

// A span record contains one complete tuned instruction or a previously
// fused pair. Values and parameter slots remain local to each instruction.
// Unlike BindTemplate, retain equal-valued operands in physical order.
type SpanInstruction struct {
	Ops  []Op
	Args []Binding
}
type SpanStep struct {
	Instructions []SpanInstruction
	original     []Op
	reads        int
	shape        string
	changes      ContinuationState
}

// A nil result is a hard boundary. Require a proof for each half of a
// packed pair before composing their register and memory effects.
func NativeSpanStep(layout string, instructions ...[]Op) *SpanStep {
	if len(instructions) < 1 || len(instructions) > 2 {
		return nil
	}
	step := &SpanStep{shape: layout}
	for _, ops := range instructions {
		if !step.addInstruction(ops) {
			return nil
		}
	}
	return step
}

func (record *SpanStep) addInstruction(ops []Op) bool {
	reads, ok := checkScalarInstruction(ops, true, decisionRead)
	if !ok {
		return false
	}
	changes, ok := continuationChanges([][]Op{ops})
	if !ok {
		return false
	}
	step := SpanInstruction{Ops: CanonicalValues(ops)}
	bind := func(width int, value uint32) Parameter {
		p := Parameter{Slot: len(step.Args), Width: width}
		step.Args = append(step.Args, Binding{p, value})
		return p
	}
	address := func(s SegRef) SegRef {
		width := 2
		if s.Kind == WorkRAM {
			width = 4
		}
		p := bind(width, s.Offset)
		s.Offset = 0
		s.AddressParameter = &p
		return s
	}
	for i, op := range step.Ops {
		switch v := op.(type) {
		case Read:
			v.Seg = address(v.Seg)
			step.Ops[i] = v
		case Write:
			v.Seg = address(v.Seg)
			step.Ops[i] = v
		case IncMem:
			v.Seg = address(v.Seg)
			step.Ops[i] = v
		case ConstI:
			step.Ops[i] = ReadParameter{Parameter: bind(v.Width, v.Value), Out: v.Out}
		}
	}
	record.shape += "\n" + OperationKey(step.Ops)
	record.reads += reads
	record.changes |= changes
	record.original = append(record.original, ops...)
	record.Instructions = append(record.Instructions, step)
	return true
}

type SpanSite struct{ Run, Start int }
type NativeSpan struct {
	Steps  []*SpanStep
	Sites  []SpanSite
	Check  WRAMBlock
	Commit ContinuationState
}

// SelectNativeSpans finds reusable windows even inside longer runs. Never
// cross a run, observer, control transfer or unprovable memory effect.
// Charge three records for the prefix, preflight and final commit. This
// static estimate favors longer windows over much more frequent short
// sequences. Only count disjoint uses.
func SelectNativeSpans(runs [][]*SpanStep, budget int) []NativeSpan {
	if budget <= 0 {
		return nil
	}
	const minSpan, maxSpan = 4, 24
	type window struct {
		length int
		sites  []SpanSite
	}
	// Intern exact typed identities to keep window keys small.
	ids := map[string]uint32{}
	index := map[string]*window{}
	var choices []*window
	for i, run := range runs {
		for j := range run {
			var b WRAMBlock
			var cursor wramCursor
			var key strings.Builder
			for k, s := range run[j:min(j+maxSpan, len(run))] {
				if s == nil || !cursor.append(&b, s.original, s.reads) {
					break
				}
				id := ids[s.shape]
				if id == 0 {
					id = uint32(len(ids) + 1)
					ids[s.shape] = id
				}
				for shift := 0; shift < 32; shift += 8 {
					key.WriteByte(byte(id >> shift))
				}
				if k+1 < minSpan {
					continue
				}
				w := index[key.String()]
				if w == nil {
					w = &window{length: k + 1}
					index[key.String()] = w
					choices = append(choices, w)
				}
				w.sites = append(w.sites, SpanSite{i, j})
			}
		}
	}
	score := func(w *window) int { return len(w.sites) * (w.length - 3) }
	sort.SliceStable(choices, func(i, j int) bool {
		a, b := choices[i], choices[j]
		if score(a) == score(b) {
			return a.length > b.length
		}
		return score(a) > score(b)
	})
	taken := make([][]bool, len(runs))
	for i, r := range runs {
		taken[i] = make([]bool, len(r))
	}
	var out []NativeSpan
	for _, w := range choices {
		if len(out) >= budget {
			break
		}
		if len(w.sites) < 2 {
			continue
		}
		var sites []SpanSite
		last := SpanSite{-1, 0}
	next:
		for _, s := range w.sites {
			if s.Run == last.Run && s.Start < last.Start+w.length {
				continue
			}
			for _, used := range taken[s.Run][s.Start : s.Start+w.length] {
				if used {
					continue next
				}
			}
			sites = append(sites, s)
			last = s
		}
		if len(sites) < 2 {
			continue
		}
		first := sites[0]
		span := NativeSpan{Steps: runs[first.Run][first.Start : first.Start+w.length], Sites: sites}
		// Guard all occurrences with the most restrictive bound for each
		// address expression. No test or operand load is moved past a store.
		for n, s := range sites {
			var cursor wramCursor
			var b WRAMBlock
			for k, step := range runs[s.Run][s.Start : s.Start+w.length] {
				taken[s.Run][s.Start+k] = true
				if !cursor.append(&b, step.original, step.reads) {
					panic("native span lost address proof")
				}
				span.Commit |= step.changes
			}
			if n == 0 {
				span.Check = b
				continue
			}
			for _, guard := range b.Guards {
				span.Check.Guards = mergeWRAMGuard(span.Check.Guards, guard)
			}
		}
		out = append(out, span)
	}
	return out
}
