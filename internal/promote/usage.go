package promote

import (
	"cmp"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Usage describes what a program does, for whoever arranges it: how often its
// routines run, what calls what, and which work RAM they use. All numbers are
// estimates from the code alone.
type Usage struct {
	Routines []RoutineUse
	RAM      []RAMUse
	Hardware []RAMUse // by pages of 256 bytes, from $2000 to $7FFF in the system banks
}

// RoutineUse is one routine. Startup, Loop and Interrupt say how often it runs
// before the main loop, in one pass of it, and in one interrupt. Pointer is for
// what only a pointer leads to, at a time nobody knows. All are zero without a
// way into the routine.
type RoutineUse struct {
	Key                               ir.HandlerKey
	Piece                             int // not zero for code that fast bodies share, see Entry
	Startup, Loop, Interrupt, Pointer float64
	// Inside is how often an average instruction runs in one run of it.
	Inside float64
	// Weight is how often an average instruction of it runs, with the loops
	// inside. It is one number to compare routines by, as for a budget.
	Weight       float64
	Instructions int
	Calls        []CallUse
}

// CallUse is a way to another routine, at the index To in Usage.Routines.
type CallUse struct {
	To    int
	Times float64 // in one run of the caller
	Jump  bool
}

// RAMUse counts accesses to 32 bytes of work RAM in one pass of the main loop,
// with an interrupt of each kind. Indexed ones start there and can go further.
// The stack is not in it.
type RAMUse struct {
	First                  uint32 // 0 to 0x1FFE0
	Reads, Writes, Indexed float64
}

// RAMLine and HardwarePage are the bytes that one RAMUse stands for.
const (
	RAMLine      = 32
	HardwarePage = 256
)

// usage has to come from a plan of all routines, before a choice leaves some
// out.
func (p *Program) usage() Usage {
	runs, within, ways := p.weigh()
	out := Usage{Routines: make([]RoutineUse, len(p.order))}
	lines, hardware := map[uint32]*RAMUse{}, map[uint32]*RAMUse{}
	for i, r := range p.order {
		u := RoutineUse{Key: r.Key, Piece: r.piece, Startup: runs[i][atStart], Loop: runs[i][inLoop], Interrupt: runs[i][onInterrupt], Pointer: runs[i][byPointer],
			Inside: r.average(within[i])}
		u.Weight = runs[i].total() * u.Inside
		for b := range r.Blocks {
			u.Instructions += len(r.Blocks[b].Code)
		}
		for _, w := range ways[i] {
			at := slices.IndexFunc(u.Calls, func(c CallUse) bool { return c.To == w.to && c.Jump == w.jump })
			if at < 0 {
				at = len(u.Calls)
				u.Calls = append(u.Calls, CallUse{To: w.to, Jump: w.jump})
			}
			u.Calls[at].Times += w.part
		}
		slices.SortFunc(u.Calls, func(a, b CallUse) int { return cmp.Or(cmp.Compare(b.Times, a.Times), cmp.Compare(a.To, b.To)) })
		out.Routines[i] = u
		if r.reason == "" {
			r.countRAM(within[i], runs[i][inLoop]+runs[i][onInterrupt]+runs[i][byPointer], lines, hardware)
		}
	}
	out.RAM, out.Hardware = inOrder(lines), inOrder(hardware)
	return out
}

func inOrder(uses map[uint32]*RAMUse) []RAMUse {
	out := make([]RAMUse, 0, len(uses))
	for _, u := range uses {
		out = append(out, *u)
	}
	slices.SortFunc(out, func(a, b RAMUse) int { return cmp.Compare(a.First, b.First) })
	return out
}

func (r *routine) countRAM(within []float64, runs float64, lines, hardware map[uint32]*RAMUse) {
	if runs == 0 {
		return
	}
	for i := range r.Blocks {
		if !r.owned(i) {
			continue
		}
		f := r.in[i]
		r.run(i, &f, func(_ *Instr, raw ir.Op, at *facts, _, _ uint8) {
			seg, width, u, ok := uses(raw)
			if !ok {
				return
			}
			first, last, _, known := at.extent(seg, width)
			if !known {
				return
			}
			to, unit := lines, uint32(RAMLine)
			switch bank := first >> 16; {
			case bank == 0x7e || bank == 0x7f:
				first, last = first-0x7e0000, last-0x7e0000
			case bank&0x7f < 0x40 && first&0xffff < 0x2000:
				first, last = first&0xffff, first&0xffff+(last-first)
			case bank&0x7f < 0x40 && first&0xffff < 0x8000:
				first, last = first&0xffff, first&0xffff+(last-first)
				to, unit = hardware, HardwarePage
			default:
				return
			}
			line := to[first/unit]
			if line == nil {
				line = &RAMUse{First: first / unit * unit}
				to[first/unit] = line
			}
			n := runs * within[i]
			if u.reads {
				line.Reads += n
			}
			if u.writes {
				line.Writes += n
			}
			if last/unit != first/unit {
				line.Indexed += n
			}
		})
	}
}
