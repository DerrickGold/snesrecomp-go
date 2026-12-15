package regions

import "github.com/DerrickGold/snesrecomp-go/internal/ir"

// LookupIndex describes a word index as (input & Mask)*Scale + offset,
// with 0 <= offset <= OffsetMax. It describes the first path through
// the IR assuming binary arithmetic, decoded widths and disjoint DP.
// Internally a zero mask denotes a bounded offset without a scale.
type LookupIndex struct {
	Mask, Scale, OffsetMax uint32
}

func (v LookupIndex) maxIndex() uint32 { return v.Mask*v.Scale + v.OffsetMax }

func (t *lookupTrace) arithmetic(op ir.Alu, a, b lookupValue) lookupValue {
	out := lookupValue{width: op.Width}
	clear := t.carryClear
	if op.Kind == ir.Add || op.Kind == ir.Sub || op.Kind == ir.Compare {
		t.carryClear = false
	}
	if op.Width != 2 {
		return out
	}
	switch op.Kind {
	case ir.And:
		if !b.literal || b.value > 0xffff {
			return out
		}
		if a.term == nil || a.term.Mask == 0 {
			out.term = &LookupIndex{OffsetMax: b.value}
		} else if a.term.OffsetMax == 0 {
			v := *a.term
			v.Mask &= b.value / v.Scale
			out.term = &v
		}
	case ir.Add:
		if !clear || a.term == nil || b.term == nil || a.term.maxIndex()+b.term.maxIndex() > 0xffff {
			return out
		}
		if a.term.Mask == 0 {
			a, b = b, a
		}
		if b.term.Mask == 0 {
			v := *a.term
			v.OffsetMax += b.term.OffsetMax
			out.term = &v
		}
	}
	return out
}

func (t *lookupTrace) shift(a lookupValue, kind ir.ShiftKind, width, steps int) lookupValue {
	t.carryClear = false
	out := lookupValue{width: width}
	if width != 2 || a.term == nil || steps <= 0 || steps > 16 {
		return out
	}
	v := *a.term
	switch kind {
	case ir.ASL:
		if v.OffsetMax != 0 || v.Scale == 0 || v.Scale > 0xffff>>steps {
			return out
		}
		t.carryClear = v.maxIndex() < 1<<(16-steps)
		v.Scale <<= steps
		v.Mask &= 0xffff / v.Scale
	case ir.LSR:
		if v.Mask != 0 && v.Scale < 1<<steps {
			return out
		}
		t.carryClear = v.OffsetMax < 1<<(steps-1)
		v.Scale >>= steps
		v.OffsetMax >>= steps
	default:
		return out
	}
	out.term = &v
	return out
}
