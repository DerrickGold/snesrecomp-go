package ir

// PackedAddress returns a direct-page or data-bank address with an optional
// live X/Y index. Direct-page indexing wraps in bank zero. Absolute indexed
// addressing carries into the bank. Never classify an indirect or tagged read.
func PackedAddress(ops []Op) (slot int, form uint8, ok bool) {
	slot = -1
	for i, raw := range ops {
		var seg SegRef
		var w int
		switch o := raw.(type) {
		case Read:
			if o.SitePC != 0 || o.SiteParameter != nil {
				return 0, 0, false
			}
			seg, w = o.Seg, o.Width
		case Write:
			seg, w = o.Seg, o.Width
		case ConstI, ReadReg, WriteReg, Alu, BitTest, SetNZ, SetFlag, Shift:
			continue
		default:
			return 0, 0, false
		}
		if slot >= 0 || seg.AddressParameter != nil || seg.Bank != nil || w < 1 || w > 2 {
			return 0, 0, false
		}
		slot = i
		switch seg.Kind {
		case AbsoluteBank:
			if seg.Offset > 0xffff {
				return 0, 0, false
			}
			form = 4
		case Direct:
			if seg.Offset > 0xff {
				return 0, 0, false
			}
		default:
			return 0, 0, false
		}
		if seg.Index != nil {
			switch *seg.Index {
			case X:
				form |= 1
			case Y:
				form |= 2
			default:
				return 0, 0, false
			}
		}
	}
	return slot, form, slot >= 0
}
