package regions

import (
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

// Trace data dependencies, not instruction adjacency. Arithmetic may
// contribute to an index, but cannot forward an unchanged pointer or payload.
// Constants are tracked only for counter seeds and indexed source lanes.
type lookupValue struct {
	term           *LookupIndex
	table, literal bool
	value          uint32
	width          int
	// A load identity prevents a stale register with the same source
	// displacement from being mistaken for the most recent payload.
	load   int
	source *uint32
}

type lookupTrace struct {
	p                    *LookupChain
	dp                   map[uint32]lookupValue
	regs                 map[ir.Reg]lookupValue
	node, serial         int
	narrow               byte
	carryClear           bool
	outer, inner         bool
	haveInput, haveTable bool
	counted, pending     bool
}

func (t *lookupTrace) direct(s ir.SegRef, width int) bool {
	if s.Offset > 0xff || width < 1 || width > 2 || s.Index != nil && s.Kind != ir.DPIndirect {
		return false
	}
	t.p.DPBytes = max(t.p.DPBytes, s.Offset+uint32(width))
	return true
}

func (t *lookupTrace) read(r ir.Read) (lookupValue, bool) {
	s := r.Seg
	if r.SitePC != 0 || r.SiteParameter != nil || s.AddressParameter != nil || s.Bank != nil {
		return lookupValue{}, false
	}
	switch s.Kind {
	case ir.Direct:
		v := t.dp[s.Offset]
		if v.width != r.Width {
			v = lookupValue{}
		}
		return v, t.direct(s, r.Width)
	case ir.AbsoluteBank:
		if _, ok := ir.IndexedBankRead(r); !ok || r.Width != 2 || t.haveTable {
			return lookupValue{}, false
		}
		term := t.regs[*s.Index].term
		if term == nil || term.Mask == 0 {
			return lookupValue{}, false
		}
		t.p.Table, t.p.TableNode, t.p.TableIndex = s.Offset, t.node, *term
		t.haveTable = true
		return lookupValue{table: true, width: 2}, true
	case ir.DPIndirect:
		if s.Index == nil || t.pending || !t.direct(s, 2) {
			return lookupValue{}, false
		}
		if !t.haveInput {
			if t.p.Loop != nil && (!t.outer || t.inner) {
				return lookupValue{}, false
			}
			t.p.InputDP, t.p.InputNode = s.Offset, t.node
			t.haveInput = true
			return lookupValue{term: &LookupIndex{Mask: 0xffff, Scale: 1}, width: r.Width}, r.Width == 2
		}
		ptr := t.dp[s.Offset]
		if ptr.width != 2 || (!ptr.table && ptr.load == 0) {
			return lookupValue{}, false
		}
		chain := t.p.Pointers
		if len(chain) == 0 || chain[len(chain)-1] != s.Offset {
			if ptr.table != (len(chain) == 0) || t.p.Loop != nil && len(t.p.Loop.Stores) > 0 {
				return lookupValue{}, false
			}
			t.p.Pointers = append(chain, s.Offset)
		}
		index := t.regs[*s.Index]
		t.pending = true
		t.serial++
		v := lookupValue{load: t.serial, width: r.Width}
		if index.literal && index.value <= 0xff {
			v.source = &index.value
		}
		return v, true
	}
	return lookupValue{}, false
}

func (t *lookupTrace) write(w ir.Write, v lookupValue) bool {
	s, l := w.Seg, t.p.Loop
	if s.AddressParameter != nil || s.Bank != nil || (t.pending && v.load != t.serial) {
		return false
	}
	switch s.Kind {
	case ir.Direct:
		if !t.direct(s, w.Width) {
			return false
		}
		// Kill a spilled value even on a one-byte partial overlap.
		for off, old := range t.dp {
			if !ir.DisjointBytes(off, old.width, s.Offset, w.Width) {
				delete(t.dp, off)
			}
		}
		if l != nil && !ir.DisjointBytes(s.Offset, w.Width, l.CounterDP, l.Width) {
			if t.outer || !v.literal || v.width < l.Width || s.Offset != l.CounterDP || w.Width < l.Width || v.value == 0 || v.value >= 1<<(l.Width*8) {
				return false
			}
			l.Seed = v.value
		}
		if v.width == w.Width {
			t.dp[s.Offset] = v
		}
	case ir.AbsoluteBank:
		if l == nil || !t.inner || !t.pending || v.source == nil || w.Width != v.width ||
			s.Index == nil || *s.Index != l.Index || l.Step < 0 {
			return false
		}
		l.Stores = append(l.Stores, LookupStore{*v.source, s.Offset + uint32(l.Step), w.Width})
	default:
		return false
	}
	t.pending = false
	return true
}

func (t *lookupTrace) modes() (m, x uint8) { return t.narrow >> 5 & 1, t.narrow >> 4 & 1 }

// assign keeps an identity only while the write delivers all of its bytes.
// Index terms describe whole words. A literal can be truncated, but half of
// a table entry or of a payload is neither.
func (t *lookupTrace) assign(w ir.RegisterWrite, v lookupValue) {
	if w.Width == 1 {
		v.term = nil
		if v.width == 2 {
			if !v.literal {
				v = lookupValue{}
			}
			v.width, v.value = 1, v.value&0xff
		}
	}
	t.regs[w.Reg] = v
}

func (t *lookupTrace) instruction(ops []ir.Op) bool {
	values := make(map[ir.Value]lookupValue)
	l := t.p.Loop
	for _, raw := range ops {
		m, x := t.modes()
		switch op := raw.(type) {
		case ir.ConstI:
			v := lookupValue{literal: true, value: op.Value, width: op.Width}
			if op.Width == 2 && op.Value <= 0xffff {
				v.term = &LookupIndex{OffsetMax: op.Value}
			}
			values[op.Out] = v
		case ir.Read:
			v, ok := t.read(op)
			if !ok {
				return false
			}
			values[op.Out] = v
		case ir.Write:
			if !t.write(op, values[op.Src]) {
				return false
			}
		case ir.ReadReg:
			if !ir.IsGeneralRegister(op.Reg) {
				return false
			}
			values[op.Out] = t.regs[op.Reg]
		case ir.WriteReg:
			if !ir.IsGeneralRegister(op.Reg) || t.inner && op.Reg == l.Index {
				return false
			}
			w, ok := ir.WriteFacts(op.Reg, op.Width, m, x)
			if !ok {
				return false
			}
			t.assign(w, values[op.Src])
		case ir.Transfer:
			tr, ok := ir.TransferFacts(op, m, x)
			if !ok || !ir.IsGeneralRegister(op.Source) || !ir.IsGeneralRegister(op.Destination) || t.inner && op.Destination == l.Index {
				return false
			}
			v := t.regs[op.Source]
			if op.Source == ir.A && tr.Width > v.width {
				v = lookupValue{} // B comes along, and nothing is known about it
			}
			t.assign(tr.RegisterWrite, v)
		case ir.ExchangeAccumulatorBytes:
			a := t.regs[ir.A]
			v := lookupValue{width: 2}
			if a.term != nil && a.term.maxIndex() <= 255 && a.term.Scale <= 255 {
				v.term = &LookupIndex{Mask: a.term.Mask, Scale: a.term.Scale << 8, OffsetMax: a.term.OffsetMax << 8}
			}
			t.regs[ir.A] = v
		case ir.ShiftRun:
			v := t.shift(t.regs[ir.A], op.Kind, op.Width, op.Count)
			w, ok := ir.WriteFacts(ir.A, op.WriteWidth, m, x)
			if !ok {
				return false
			}
			t.assign(w, v)
		case ir.Shift:
			values[op.Out] = t.shift(values[op.Src], op.Kind, op.Width, 1)
		case ir.Alu:
			if op.Out == nil {
				return false
			}
			values[*op.Out] = t.arithmetic(op, values[op.LHS], values[op.RHS])
		case ir.IncReg:
			if t.inner && op.Reg == l.Index {
				l.Step += op.Delta
			}
			v := t.regs[op.Reg]
			w, ok := ir.WriteFacts(op.Reg, 0, m, x)
			if ok && v.literal && w.Width == v.width {
				v.term = nil
				v.value = (v.value + uint32(op.Delta)) & value.Mask(w.Width)
			} else {
				v = lookupValue{}
			}
			t.regs[op.Reg] = v
		case ir.IncMem:
			if !t.inner || t.counted || !t.direct(op.Seg, op.Width) || l.Seed == 0 || op.Seg.Offset != l.CounterDP || op.Width != l.Width || op.Delta != -1 {
				return false
			}
			delete(t.dp, l.CounterDP)
			t.counted = true
		case ir.RepFlags, ir.SepFlags:
			change, _ := ir.StatusFacts(op)
			t.narrow = change.Apply(t.narrow)
			if change.Mask&1 != 0 {
				t.carryClear = !change.Set
			}
			if change.NarrowsIndex() {
				delete(t.regs, ir.X)
				delete(t.regs, ir.Y)
			}
		case ir.SetFlag:
			if op.Flag != ir.C {
				return false
			}
			t.carryClear = op.Value == 0
		case ir.SetNZ, ir.Goto, ir.CondBranch, ir.Nop:
		default:
			return false
		}
	}
	return true
}
