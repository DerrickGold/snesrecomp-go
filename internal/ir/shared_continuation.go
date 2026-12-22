package ir

import (
	"fmt"
	"strings"
)

// SharedContinuation gives a checked region a caller-independent exit ABI.
// Exits are block indices in this flow, in first-edge order. The key keeps
// the distinction between a repeated exit and a new exit, but never embeds
// the destination's address or the owner's block numbering.
type SharedContinuation struct {
	Region WRAMRegion
	Exits  []int
	Key    string
}

// liveWidthWrite names the register whose write takes its width from the live
// M or X. It is empty if both modes write the same bytes.
func liveWidthWrite(raw Op) Reg {
	write := func(mode uint8) (w RegisterWrite, ok bool) {
		switch op := raw.(type) {
		case IncReg:
			return WriteFacts(op.Reg, 0, mode, mode)
		case Transfer:
			t, ok := TransferFacts(op, mode, mode)
			return t.RegisterWrite, ok
		case WriteReg:
			return WriteFacts(op.Reg, op.Width, mode, mode)
		}
		return w, false
	}
	wide, ok := write(0)
	if narrow, _ := write(1); !ok || wide.Width == narrow.Width {
		return ""
	}
	return wide.Reg
}

func (f RoutineFlow) SharedContinuations() []SharedContinuation {
	var paths []SharedContinuation
	for _, r := range f.wramRegions(sharedPaths) {
		indices := make(map[int]int, len(r.Nodes))
		for j, id := range r.Nodes {
			indices[id] = j
		}
		exits := make(map[int]int)
		var out []int
		var key strings.Builder
		for j, id := range r.Nodes {
			b := f.Blocks[id]
			effect := r.Blocks[j]
			// The terminal is represented by its condition and the ordered
			// edges. A Goto operand is a label, never a data constant.
			fmt.Fprintf(&key, "block %d kind %d\n", j, effect.Terminal)
			// Loads, arithmetic and constants already carry exact byte widths.
			// Pin any additional width implied by the live register mode.
			for _, g := range effect.Guards {
				if g.Delta != 0 {
					fmt.Fprintf(&key, "index width %d\n", b.X)
				}
			}
			for _, ins := range b.Instructions[:effect.Body] {
				for _, raw := range ins {
					switch liveWidthWrite(raw) {
					case A:
						fmt.Fprintf(&key, "A width %d\n", b.M)
					case X, Y:
						fmt.Fprintf(&key, "index width %d\n", b.X)
					}
				}
				key.WriteString(OperationKey(CanonicalValues(ins)))
				key.WriteByte('\n')
			}
			if effect.Terminal == FlowTaken {
				br := b.Instructions[effect.Body][0].(CondBranch)
				fmt.Fprintf(&key, "if %s=%d\n", br.Flag, br.TakeIf)
			}
			for _, edge := range b.Exit.Edges {
				if k, inside := indices[edge.Target]; inside {
					fmt.Fprintf(&key, "edge %d local %d\n", edge.Kind, k)
					continue
				}
				k, seen := exits[edge.Target]
				if !seen {
					k = len(out)
					exits[edge.Target] = k
					out = append(out, edge.Target)
				}
				fmt.Fprintf(&key, "edge %d exit %d\n", edge.Kind, k)
			}
		}
		if len(out) >= 2 {
			paths = append(paths, SharedContinuation{Region: r, Exits: out, Key: key.String()})
		}
	}
	return paths
}
