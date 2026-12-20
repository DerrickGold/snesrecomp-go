// Package regionfx inventories decoded data accesses and instruction costs.
// It never authorizes moving an event across guest instructions. In particular,
// disjoint data footprints say nothing about live CPU registers, DMA, mapper
// changes, observers, termination, or timing-sensitive code.
package regionfx

import (
	"cmp"
	"slices"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Span is half open. wram uses physical byte offsets (including mirrors).
// dp and db are offsets relative to unresolved live D and DB:0. cart retains
// the guest bus address. The latter three always have an Unknown reason.
type Span struct {
	Space string `json:"space"`
	Start uint32 `json:"start"`
	End   uint32 `json:"end"`
}

type Effects struct {
	Reads      []Span   `json:"reads,omitempty"`
	Writes     []Span   `json:"writes,omitempty"`
	StackRead  bool     `json:"stack_read,omitempty"`
	StackWrite bool     `json:"stack_write,omitempty"`
	Device     bool     `json:"may_touch_device,omitempty"`
	Wait       bool     `json:"recognized_wait,omitempty"`
	ChangesI   bool     `json:"changes_i,omitempty"`
	Unknown    []string `json:"unknown,omitempty"`
}

func (e *Effects) add(other Effects) {
	e.Reads = append(e.Reads, other.Reads...)
	e.Writes = append(e.Writes, other.Writes...)
	e.StackRead = e.StackRead || other.StackRead
	e.StackWrite = e.StackWrite || other.StackWrite
	e.Device = e.Device || other.Device
	e.Wait = e.Wait || other.Wait
	e.ChangesI = e.ChangesI || other.ChangesI
	e.Unknown = append(e.Unknown, other.Unknown...)
}

func (e *Effects) unknown(s string) { e.Unknown = append(e.Unknown, s) }

func coalesce(in []Span) []Span {
	slices.SortFunc(in, func(a, b Span) int {
		if a.Space != b.Space {
			return cmp.Compare(a.Space, b.Space)
		}
		return cmp.Compare(a.Start, b.Start)
	})
	out := in[:0]
	for _, r := range in {
		if n := len(out); n > 0 && out[n-1].Space == r.Space && out[n-1].End >= r.Start {
			out[n-1].End = max(out[n-1].End, r.End)
		} else {
			out = append(out, r)
		}
	}
	return out
}

func (e *Effects) normalize() {
	e.Reads = coalesce(e.Reads)
	e.Writes = coalesce(e.Writes)
	slices.Sort(e.Unknown)
	e.Unknown = slices.Compact(e.Unknown)
}

func (e *Effects) access(s ir.SegRef, width int, read, write bool) {
	if width < 1 || width > 2 || s.AddressParameter != nil {
		e.unknown("dynamic-access")
		e.Device = true
		return
	}
	// Keep the full hardware index range, even after status changes.
	length := uint32(width)
	if s.Index != nil {
		length += 0xffff
	}
	r := Span{Start: s.Offset, End: s.Offset + length}
	if r.End <= r.Start {
		e.unknown("wrapped-address")
		return
	}
	switch s.Kind {
	case ir.WorkRAM:
		r.Space = "wram"
		if r.End > 0x20000 {
			e.unknown("wrapped-address")
		}
	case ir.Direct:
		r.Space = "dp"
		e.unknown("direct-page")
		e.Device = true
	case ir.AbsoluteBank:
		r.Space = "db"
		e.unknown("data-bank")
		e.Device = true
	case ir.Long:
		if s.Bank == nil || s.Offset > 0xffff {
			e.unknown("invalid-long")
			e.Device = true
			return
		}
		bank := uint32(*s.Bank)
		switch {
		case bank >= 0x7e && bank <= 0x7f && (bank-0x7e)*65536+r.End <= 0x20000:
			r.Space = "wram"
			r.Start += (bank - 0x7e) * 65536
			r.End += (bank - 0x7e) * 65536
		case bank&0x7f < 0x40 && r.End <= 0x2000:
			r.Space = "wram"
		case bank&0x7f < 0x40 && r.Start >= 0x2000 && r.End <= 0x8000:
			e.Device = true
			r.Space = "io"
			// A result read can observe operand writes at a different address.
			if (write && !read && r.Start >= 0x4202 && r.End <= 0x4207) || (read && !write && r.Start >= 0x4214 && r.End <= 0x4218) {
				r.Space = "cpu-math"
			} else {
				e.unknown("device")
			}
		default:
			r.Space = "cart"
			r.Start += bank * 65536
			r.End += bank * 65536
			e.unknown("mapping-or-bank-crossing")
			e.Device = true
		}
	case ir.Stack:
		// A stack-relative offset need not lie within the push/pop window.
		e.StackRead = e.StackRead || read
		e.StackWrite = e.StackWrite || write
		e.unknown("stack-relative")
		e.Device = true
		return
	default:
		if s.Kind == ir.StackRelativeIndirectY {
			e.StackRead = true
		}
		e.unknown("indirect-address")
		e.Device = true
		return
	}
	if read {
		e.Reads = append(e.Reads, r)
	}
	if write {
		e.Writes = append(e.Writes, r)
	}
}

func (e *Effects) observe(operation ir.Op) {
	switch op := operation.(type) {
	case ir.Read:
		e.access(op.Seg, op.Width, true, false)
	case ir.Write:
		e.access(op.Seg, op.Width, false, true)
	case ir.IncMem:
		e.access(op.Seg, op.Width, true, true)
	case ir.BitSetMem:
		e.access(op.Seg, op.Width, true, true)
	case ir.BitClearMem:
		e.access(op.Seg, op.Width, true, true)
	case ir.PushReg, ir.Push:
		e.StackWrite = true
	case ir.PullReg:
		e.StackRead = true
		if op.Reg == ir.P {
			e.ChangesI = true
			e.unknown("restored-status")
		}
	case ir.Pull:
		e.StackRead = true
	case ir.PushEffectiveAddress:
		e.StackWrite = true
		if op.Seg.Kind == ir.DPIndirect {
			e.access(ir.SegRef{Kind: ir.Direct, Offset: op.Seg.Offset}, 2, true, false)
		}
	case ir.Call:
		e.StackWrite = true
		if op.Indirect || op.Target == nil {
			e.unknown("indirect-call")
			e.Device = true
		}
	case ir.Return:
		e.StackRead = true
		if op.Interrupt {
			e.ChangesI = true
		}
		if op.OwnFrameWord {
			e.unknown("return-shuttle")
		}
	case ir.SetFlag:
		e.ChangesI = e.ChangesI || op.Flag == ir.I
	case ir.SepFlags:
		e.ChangesI = e.ChangesI || op.Mask&4 != 0
	case ir.RepFlags:
		e.ChangesI = e.ChangesI || op.Mask&4 != 0
	case ir.ExchangeCarryEmulation:
		e.unknown("emulation-mode")
	case ir.Stop:
		e.Wait = true
		e.unknown("stop")
	case ir.Break:
		e.StackWrite = true
		e.ChangesI = true
		e.unknown("software-interrupt")
	case ir.BlockMove:
		e.Device = true
		e.unknown("block-move")
	case ir.IndirectGoto:
		e.Device = true
		e.unknown("indirect-jump")
	case ir.WriteReg:
		switch op.Reg {
		case ir.S:
			e.unknown("stack-pointer")
		case ir.P, ir.I:
			e.ChangesI = true
		}
	case ir.Transfer:
		if op.Destination == ir.S {
			e.unknown("stack-pointer")
		}
	case ir.ReadReg, ir.ConstI, ir.Alu, ir.Shift, ir.IncReg, ir.BitTest, ir.SetNZ, ir.CondBranch, ir.Goto, ir.ExchangeAccumulatorBytes, ir.Nop:
	default:
		e.unknown("unmodeled-op")
	}
}

// MemoryOverlap compares data accesses under the stated low-WRAM stack
// condition. It includes call/return traffic and the automatic interrupt
// stack frame. Unknown mappings or open paths cannot prove disjointness.
func MemoryOverlap(a, b Effects) string {
	if len(a.Unknown) != 0 || len(b.Unknown) != 0 {
		return "unknown"
	}
	conflict := func(x, y []Span) bool {
		for _, p := range x {
			for _, q := range y {
				if p.Space == q.Space && (p.Space == "cpu-math" || p.Start < q.End && q.Start < p.End) {
					return true
				}
			}
		}
		return false
	}
	stack := func(in []Span) bool {
		for _, r := range in {
			if r.Space == "wram" && r.Start < 0x2000 {
				return true
			}
		}
		return false
	}
	overlap := func(x, y Effects) bool {
		return conflict(x.Writes, y.Reads) || conflict(x.Writes, y.Writes) ||
			x.StackWrite && (y.StackRead || y.StackWrite || stack(y.Reads) || stack(y.Writes)) ||
			y.StackRead && stack(x.Writes)
	}
	if overlap(a, b) || overlap(b, a) {
		return "possible-overlap"
	}
	return "disjoint"
}
