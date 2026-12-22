package regions

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// Selection restricts which additional proofs to attempt. An observation
// can never establish legality or relax an entry or continuation guard.
type Selection struct {
	Profile                             *Profile
	Countdown, Stack, MultiExit, Rounds bool
	Hot                                 map[ir.HandlerKey]bool
}

func (s Selection) allow(k ir.HandlerKey) bool { return s.Hot == nil || s.Hot[k] }

// Countdown expresses an upper bound on the second cursor at the last
// header. Min=0 for BPL, Min=Decrement for aligned BNE.
type Countdown struct {
	Counter, Cursor         ir.Reg
	Advance, Decrement, Min uint32
}

// All paths must agree on stack depth at joins. The header and every
// public exit require the entry stack. Nothing may read above that stack.
func (p *StatePlan) stackBalance() bool {
	seen := make([]bool, len(p.Blocks))
	seen[0] = true
	queue := []int{0}
	for i := 0; i < len(queue); i++ {
		b := &p.Blocks[queue[i]]
		depth := b.StackIn
		for _, e := range b.effects {
			if e.Stack.Pull {
				depth -= e.Stack.Width
			} else {
				depth += e.Stack.Width
			}
			if depth < 0 || depth > maxStateStack {
				return false
			}
			b.StackPeak = max(b.StackPeak, depth)
		}
		p.StackBytes = max(p.StackBytes, b.StackPeak)
		b.StackOut = depth
		for _, to := range []int{b.Next, b.Taken} {
			if to == Retry {
				continue
			}
			if to <= Leave {
				if depth != 0 {
					return false
				}
				continue
			}
			if seen[to] {
				if p.Blocks[to].StackIn != depth {
					return false
				}
				continue
			}
			seen[to] = true
			p.Blocks[to].StackIn = depth
			queue = append(queue, to)
		}
	}
	return len(queue) == len(p.Blocks)
}
