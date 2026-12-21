package regions

import (
	"cmp"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// StructuredLoop records a local cycle, its call sites and transitive effects.
// Header and Latch are -1 when not unique. Index and Step describe the latch
// even when some other block may write the index. Only a non-nil Induction
// establishes a recurrence, conditional on checking its range and alignment
// at entry. Neither the recurrence nor a pattern proves address safety.
type StructuredLoop struct {
	Header, Latch int
	Members       []int
	Calls         []int      `json:",omitempty"`
	Exits         []Exit     `json:",omitempty"`
	Index         ir.Reg     `json:",omitempty"`
	Step          int        `json:",omitempty"`
	InductionMiss string     `json:",omitempty"`
	Induction     *Induction `json:",omitempty"`
	Effects       FunctionEffects
	Views         []DataView `json:",omitempty"`
	Patterns      []string   `json:",omitempty"`
}

// DataView groups explicit local operands by address space and index.
// Offset is relative to Base. Indirect pointers with different slots keep
// separate views. Stride is the signed header-to-header step, zero when
// unknown. Fields may overlap or describe parallel arrays. Neither alignment
// nor the absence of aliases follows from this layout.
type DataView struct {
	Kind   ir.SegKind
	Bank   *byte `json:",omitempty"`
	Base   uint32
	Index  ir.Reg `json:",omitempty"`
	Stride int    `json:",omitempty"`
	Fields []DataField
}

type DataField struct {
	Offset               uint32
	Width, Reads, Writes int
}

func (p *Program) liftLoop(i int, effects []FunctionEffects) StructuredLoop {
	g := p.graph
	r := &g.Loops[i]
	l := StructuredLoop{Header: -1, Latch: -1, Members: r.Members, Exits: r.Exits}
	if len(r.Entries) == 1 {
		l.Header = r.Entries[0]
	}
	backedges := 0
	for _, id := range l.Members {
		n := &g.Nodes[id]
		l.Effects.merge(effects[id])
		if s := n.Site; s != nil {
			l.Calls = append(l.Calls, id)
			if s.Entry >= 0 {
				l.Effects.merge(p.Functions[s.Entry].Effects)
			}
		}
		n.localEdges(len(r.Guards) > 0, func(to int) {
			if to == l.Header {
				l.Latch = id
				backedges++
			}
		})
	}
	if backedges != 1 {
		l.Latch = -1
		l.InductionMiss = "latch-count"
		if l.Header < 0 {
			l.InductionMiss = "entry-count"
		}
	} else {
		l.InductionMiss = p.recurrence(&l, effects)
	}
	l.Views = layout(g, l.Members, l.Index, l.Step, l.Induction != nil)
	l.classify()
	return l
}

// Reject any conflicting write, including in a nested call. A later pass
// may recover additional cases by proving a saved index survives all stores.
func (p *Program) recurrence(l *StructuredLoop, effects []FunctionEffects) string {
	g := p.graph
	n := &g.Nodes[l.Latch]
	branch, ok := n.localBranch()
	if !ok || n.Next[1] != l.Header || len(n.Body) < 2 {
		return "latch-shape"
	}
	end := len(n.Body) - 1
	stop, r, compare := immediateALU(n.Body[end-1], ir.Compare)
	if compare {
		c := n.Body[end-1][2].(ir.Alu)
		if c.Width != 2-int(n.Last.X) || c.Omit != 0 {
			return "compare-width-or-flags"
		}
		end--
	} else {
		op, ok := single[ir.IncReg](n.Body[end-1])
		if !ok {
			return "latch-update"
		}
		r = op.Reg
	}
	if r != ir.X && r != ir.Y {
		return "non-index"
	}
	step, end := latchStep(n.Body[:end], r, compare)
	limit := uint32(0xffff) >> (8 * n.Last.X)
	if step == 0 || step > int(limit) || step < -int(limit) {
		return "step-range"
	}
	l.Index, l.Step = r, step
	if branch.TakeIf != 0 {
		return "branch-sense"
	}
	if l.Effects.Unknown {
		return "unknown-effects"
	}
	for _, id := range l.Members {
		m := &g.Nodes[id]
		if m.Owner != n.Owner {
			return "owner"
		}
		if m.Start.X != n.Last.X || m.Last.X != n.Last.X {
			return "index-width"
		}
		if id == l.Latch {
			if writesIndex(m.Body[:end], r) {
				return "latch-index-write"
			}
		} else if effects[id].Defs.Has(r) {
			return "body-index-write"
		}
		if s := m.Site; s != nil {
			if s.Entry < 0 {
				return "open-call"
			}
			if p.Functions[s.Entry].Effects.Defs.Has(r) {
				return "callee-index-write"
			}
		}
	}
	ind := &Induction{Reg: r, Stride: 1}
	switch {
	case compare && step > 0 && stop > 0 && stop <= limit:
		d := uint32(step)
		switch branch.Flag {
		case ir.ZF:
			if d > stop || d&(d-1) != 0 {
				return "equality-stride"
			}
			ind.Min, ind.Max, ind.Stride = stop%d, stop-d, d
		case ir.C:
			if stop-1+d > limit {
				return "wrap"
			}
			ind.Max = stop - 1
		default:
			return "compare-flag"
		}
	case !compare && step < 0 && branch.Flag == ir.N && uint32(-step) <= limit/2+1:
		ind.Max = limit / 2
	case !compare && step < 0 && branch.Flag == ir.ZF:
		d := uint32(-step)
		if d&(d-1) != 0 {
			return "descending-stride"
		}
		ind.Min, ind.Max, ind.Stride = d, limit, d
	default:
		return "termination"
	}
	l.Induction = ind
	return ""
}

// Views for a whole decoded function are available on demand, without
// assuming the same stride across loops or unrelated uses of one register.
func (p *Program) FunctionViews(owner int) []DataView {
	if p.graph == nil || p.Functions[owner] == nil {
		return nil
	}
	return layout(p.graph, p.Functions[owner].Members, "", 0, false)
}

func layout(g *Graph, ids []int, index ir.Reg, step int, proven bool) []DataView {
	type key struct {
		kind  ir.SegKind
		bank  int
		index ir.Reg
		slot  uint32
	}
	type field struct {
		view   int
		offset uint32
		width  int
	}
	views := make(map[key]int)
	fields := make(map[field]int)
	var out []DataView
	for _, id := range ids {
		for _, ins := range g.Nodes[id].Body {
			for _, op := range ins {
				s, w, read, write := memoryOperand(op)
				if (!read && !write) || s.AddressParameter != nil {
					continue
				}
				k := key{kind: s.Kind, bank: -1}
				if s.Bank != nil {
					k.bank = int(*s.Bank)
				}
				if s.Index != nil {
					k.index = *s.Index
				}
				switch s.Kind {
				case ir.WorkRAM, ir.Direct, ir.AbsoluteBank, ir.Long, ir.Stack:
				default:
					k.slot = s.Offset
				}
				j, ok := views[k]
				if !ok {
					j = len(out)
					views[k] = j
					v := DataView{Kind: s.Kind, Bank: s.Bank, Base: s.Offset, Index: k.index}
					if proven && k.index == index {
						v.Stride = step
					}
					out = append(out, v)
				}
				v := &out[j]
				v.Base = min(v.Base, s.Offset)
				addr := field{j, s.Offset, w}
				i, ok := fields[addr]
				if !ok {
					i = len(v.Fields)
					fields[addr] = i
					v.Fields = append(v.Fields, DataField{Offset: s.Offset, Width: w})
				}
				if read {
					v.Fields[i].Reads++
				}
				if write {
					v.Fields[i].Writes++
				}
			}
		}
	}
	for _, v := range out {
		slices.SortFunc(v.Fields, func(a, b DataField) int {
			return cmp.Or(cmp.Compare(a.Offset, b.Offset), cmp.Compare(a.Width, b.Width))
		})
		for i := range v.Fields {
			v.Fields[i].Offset -= v.Base
		}
	}
	return out
}

// Patterns describe candidates only. Multiple tags can refer to the same
// loop, and no tag is authority to skip branches, calls or address checks.
func (l *StructuredLoop) classify() {
	if l.Step != 0 {
		l.Patterns = append(l.Patterns, "indexed-loop")
		if len(l.Calls) != 0 {
			l.Patterns = append(l.Patterns, "indexed-calls")
		}
	}
	if l.Effects.Indirect {
		l.Patterns = append(l.Patterns, "indirect")
	}
	reads, writes := 0, 0
	multiple := false
	for _, v := range l.Views {
		if v.Index == "" {
			continue
		}
		multiple = multiple || len(v.Fields) > 1
		for _, f := range v.Fields {
			if f.Reads != 0 {
				reads++
			}
			if f.Writes != 0 {
				writes++
			}
		}
	}
	if multiple {
		l.Patterns = append(l.Patterns, "indexed-fields")
	}
	if reads > 0 {
		l.Patterns = append(l.Patterns, "indexed-read")
	}
	if writes > 0 {
		l.Patterns = append(l.Patterns, "indexed-store")
	}
	if reads > 0 && writes > 1 {
		l.Patterns = append(l.Patterns, "scatter")
	}
}
