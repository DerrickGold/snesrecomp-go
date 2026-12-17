package ir

import (
	"encoding/json"
	"fmt"
)

// DSP1Projection contains one guarded command byte and three input words.
// The fallback executes the original bus transfers in order.
type DSP1Projection struct{ Ops []Op }
type DSP1ProjectionRead struct{ Read }

// IsDSP1ProjectionRead recognizes the data and status ports before packing.
// A long operand names its bank even when DB points elsewhere. Restrict
// literal banks to the HiROM DSP-1 windows in cart_chip_window. Absolute
// reads retain the live DB. The runtime checks the actual cart and falls
// back to an ordinary read outside an active projection.
func IsDSP1ProjectionRead(read Read) bool {
	seg := read.Seg
	if (read.Width != 1 && read.Width != 2) || read.SitePC != 0 || read.SiteParameter != nil ||
		seg.Index != nil || seg.AddressParameter != nil || (seg.Offset != 0x6000 && seg.Offset != 0x7000) {
		return false
	}
	switch seg.Kind {
	case AbsoluteBank:
		return seg.Bank == nil
	case Long:
		return seg.Bank != nil && *seg.Bank&0x7f < 0x20
	default:
		return false
	}
}

func DSP1DataPort(seg SegRef) bool {
	return seg.Kind == AbsoluteBank && seg.Offset == 0x6000 && seg.Index == nil && seg.AddressParameter == nil
}

// ProjectionPayloadSafe accepts only CPU-local work and low direct-page
// WRAM accesses. The runtime guard proves D=0, X<0x1f00, cartridge routing,
// command $06, firmware state, and absence of observing hooks.
func ProjectionPayloadSafe(operation Op) bool {
	local := func(seg SegRef, width int) bool {
		return (width == 1 || width == 2) && seg.Kind == Direct && seg.Offset < 0x100 &&
			seg.AddressParameter == nil && (seg.Index == nil || *seg.Index == X)
	}
	switch op := operation.(type) {
	case ConstI, ReadReg, Alu, Shift, BitTest, SetNZ, Nop, RepFlags, SepFlags:
		return true
	case SetFlag:
		return op.Flag == C || op.Flag == V || op.Flag == N || op.Flag == ZF || op.Flag == DF || op.Flag == I
	case WriteReg:
		return op.Reg == A
	case IncReg:
		return op.Reg == A
	case Read:
		return op.SitePC == 0 && op.SiteParameter == nil && local(op.Seg, op.Width)
	case Write:
		return local(op.Seg, op.Width)
	default:
		return false
	}
}

// Preserve operation kinds inside the transaction's structural identity.
// REP and SEP, for example, have identical fields and different effects.
func (projection DSP1Projection) MarshalJSON() ([]byte, error) {
	type operation struct {
		Kind  string
		Value Op
	}
	values := make([]operation, 0, len(projection.Ops))
	for _, op := range projection.Ops {
		values = append(values, operation{fmt.Sprintf("%T", op), op})
	}
	return json.Marshal(values)
}

// GuardedProjection specializes the CPU-local operations between the command
// write and the last input word. The caller must prove D=0 and X < 0x1f00
// and that direct WRAM can bypass the bus. The longest accepted word covers
// 0x1eff + 0xff through 0x1fff, inside the low mirror.
func GuardedProjection(payload []Op) ([]Op, bool) {
	fast := make([]Op, len(payload))
	ports := 0
	for i, op := range payload {
		if w, ok := op.(Write); ok && DSP1DataPort(w.Seg) {
			ports++
			if w.Width != 2 || ports > 3 || (ports == 3 && i+1 != len(payload)) {
				return nil, false
			}
			fast[i] = op
			continue
		}
		if !ProjectionPayloadSafe(op) {
			return nil, false
		}
		switch v := op.(type) {
		case Read:
			v.Seg.Kind = WorkRAM
			op = v
		case Write:
			v.Seg.Kind = WorkRAM
			op = v
		}
		fast[i] = op
	}
	return fast, ports == 3
}
