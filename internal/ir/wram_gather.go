package ir

// WRAMGather describes one straight-line run that can use local registers.
// MaxD is the largest safe direct page. FullBank requires DB=$7E/$7F and
// LowBank requires the low WRAM mirror and internal registers. Both exclude
// mapper activity. Resolve each pointer at its original position since an
// earlier store can rewrite it.
type WRAMGather struct {
	Count, Pointers, Stores                          int
	MaxD                                             uint32
	Math                                             int
	Multiplicand, Product, Binary, FullBank, LowBank bool
	DirectOps                                        int
}

// A multiply can be local only when both factors were written in this
// run. A word write to $4202 sets the multiplicand and triggers the product.
// The bus charges one hardware access for a word as well as for a byte.
func (p *WRAMGather) multiplier(off uint32, w int, read bool) bool {
	switch {
	case !read && off == 0x4202:
		p.Multiplicand = true
		if w == 2 {
			p.Product = true
		}
	case !read && off == 0x4203 && p.Multiplicand && w == 1:
		p.Product = true
	case read && off == 0x4216 && p.Product:
	case read && off == 0x4217 && p.Product && w == 1:
	default:
		return false
	}
	p.Math++
	p.LowBank = true
	return true
}

func (p *WRAMGather) address(s SegRef, w int, read bool) bool {
	if (w != 1 && w != 2) || s.Bank != nil || s.AddressParameter != nil || s.Offset > 0xffff {
		return false
	}
	if s.Index != nil && *s.Index != X && *s.Index != Y {
		return false
	}
	switch s.Kind {
	case DPIndirect:
		if !read || s.Offset > 0xff {
			return false
		}
		p.FullBank = true
		p.Pointers++
		p.MaxD = min(p.MaxD, 0x1ffe-s.Offset)
	case Direct:
		if s.Offset > 0xff {
			return false
		}
		high := s.Offset + uint32(w)
		if s.Index != nil {
			high += 255
		}
		p.DirectOps++
		p.MaxD = min(p.MaxD, 0x2000-high)
	case AbsoluteBank:
		if s.Index == nil && !p.FullBank && p.multiplier(s.Offset, w, read) {
			return true
		}
		p.DirectOps++
		last := s.Offset + uint32(w) - 1
		if s.Index != nil {
			last += 255
		}
		if last < 0x2000 && !p.FullBank {
			p.LowBank = true
		} else {
			p.FullBank = true
		}
		if last >= 65536 {
			return false
		}
	default:
		return false
	}
	return true
}

func (p *WRAMGather) instruction(ops []Op) bool {
	if len(ops) == 0 {
		return false
	}
	for _, raw := range ops {
		switch v := raw.(type) {
		case Read:
			if v.SitePC != 0 || v.SiteParameter != nil || !p.address(v.Seg, v.Width, true) {
				return false
			}
		case Write:
			if !p.address(v.Seg, v.Width, false) {
				return false
			}
			p.Stores++
		case ReadReg:
			if !IsGeneralRegister(v.Reg) {
				return false
			}
		case WriteReg:
			if !IsGeneralRegister(v.Reg) || v.Width < 0 || v.Width > 2 || (v.Reg != A && v.Width == 2) {
				return false
			}
		case Transfer:
			if !IsGeneralRegister(v.Source) || !IsGeneralRegister(v.Destination) {
				return false
			}
		case RepFlags:
			if v.Mask != 0x20 {
				return false
			}
		case SepFlags:
			if v.Mask != 0x20 {
				return false
			}
		case IncReg:
			if (v.Reg != X && v.Reg != Y) || !validIncrement(v) {
				return false
			}
		case IncMem:
			if (v.Delta != 1 && v.Delta != -1) || v.Seg.Kind != Direct || !p.address(v.Seg, v.Width, false) {
				return false
			}
		case Alu:
			if v.Kind == Add || v.Kind == Sub {
				p.Binary = true
			}
		case SetFlag:
			if v.Flag != C || (v.Value != 0 && v.Value != 1) {
				return false
			}
		case ConstI, SetNZ, Shift, ShiftRun, BitTest, ExchangeAccumulatorBytes:
		default:
			return false
		}
	}
	return true
}

// PlanWRAMGather permits only 8-bit indices. DB $7E/$7F plus a 16-bit
// pointer, an 8-bit index and one extra byte reaches at most $80:00FF.
// That entire overflow is the low WRAM mirror, even across $7F:FFFF.
func PlanWRAMGather(instructions [][]Op) (WRAMGather, bool) {
	p := WRAMGather{MaxD: 0x1fff}
	for _, ops := range instructions {
		next := p
		if !next.instruction(ops) || next.FullBank && next.LowBank {
			break
		}
		next.Count++
		p = next
	}
	// Leave short blocks to compact instruction sharing. The guard and
	// slow copy cost more than a handful of independent WRAM accesses.
	return p, (p.Pointers >= 2 && p.Stores >= 2) ||
		(p.Math >= 3 && p.Product) ||
		(p.Math == 0 && p.DirectOps >= 3 && p.Count >= 6 && (!p.FullBank || p.Pointers > 0))
}
