package ir

import (
	pricing "github.com/DerrickGold/snesrecomp-go/internal/ir/cost"
	"math/bits"
)

// An alternate handler consumes dictionary space even for a short body.
// Require two eliminated flag calculations to justify a separate template.
func WorthStateChange(dead ContinuationState) bool {
	return bits.OnesCount16(uint16(dead)) >= 2
}

// StateCost is a relative static score, not a cycle prediction. Count
// proposed removals and new checks separately from the amount of code
// duplicated alongside a fallback. No target constants or samples.
type StateCost pricing.Estimate

func (p StateCost) Worthwhile() bool {
	return pricing.Estimate(p).Net(1) > 0
}

func stateFields(s ContinuationState) int { return bits.OnesCount16(uint16(s)) }

func (p *StateCost) guard(b WRAMBlock) {
	p.Setup += 2 * len(b.Guards)
	if b.CheckDB {
		p.Setup++
	}
	if b.Binary {
		p.Setup++
	}
	p.Extra += 2*b.Reads + 3*b.Writes
}

// Direct calls remove one activation and return. A partial path also
// retains the complete ordinary call. Price the decline using all work
// needed before a restart. A delayed push avoids backup and restoration.
func (s *LeafSummary) Cost() StateCost {
	p := StateCost{Saved: 18 + 2*s.Memory.Body, Setup: 6 + stateFields(s.Inputs) + stateFields(s.Outputs), Extra: 2 * s.Memory.Body}
	p.guard(s.Memory)
	if g := s.Graph; g != nil {
		p.Extra += 2 * len(g.Nodes)
		p.Saved += 14 * g.Calls
		p.Setup += 3 * g.Calls
		if g.Partial {
			p.Retry = 4 + 2*len(g.Nodes[0].Body)
			if g.DeferredStack() == 0 {
				p.Retry += 10 + 2*s.Memory.Reads
			}
		}
	}
	return p
}

// Keep existing loop and owner priorities among profitable candidates.
// A packed span or local region pays setup once per entry and saves
// dispatches for the instructions that remain local.
func (s RegionState) Cost(body int, checks []WRAMBlock, loop bool) StateCost {
	var fields ContinuationState
	for _, a := range s.Commit {
		fields |= a.After
	}
	p := StateCost{Saved: 4*body + 3*(len(s.Commit)-1), Setup: 4 + stateFields(s.Inputs) + stateFields(fields), Extra: 2 * body}
	for _, b := range checks {
		p.guard(b)
	}
	if loop {
		p.Saved += 4 * body
	}
	return p
}

// Whole-run promotion removes record dispatches but introduces a second
// copy of the body. Distinct static uses can amortize that copy.
func (w WholeRun) Cost(inputs []RunCandidate) StateCost {
	n := len(inputs[w.Runs[0]].Records)
	p := StateCost{Setup: 3 + len(w.Parameters), Extra: 4 * n}
	for _, i := range w.Runs {
		p.Saved += n * min(4, inputs[i].References) * 3
	}
	return p
}

// Separate state templates are only worth introducing for recurrent
// shapes. Canonicalize SSA numbers and normalize operands before counting.
func StateTemplate(ins []Op) (string, int) {
	t, ok := BindTemplate(ins)
	if !ok {
		return "", 0
	}
	return "write/" + OperationKey(CanonicalValues(t.Ops)), 2 + len(t.Ops) + 2*len(t.Bindings)
}
