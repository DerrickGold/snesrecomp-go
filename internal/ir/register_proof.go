package ir

// WriteSpan describes an already selected operation. An ordered PPU table
// remains a table even when it shares its preflight with channel setup.
type WriteSpan struct {
	Program RegisterProgram
	PPU     PPUWriteRun
}

func (s WriteSpan) Count() int { return s.Program.Count + s.PPU.Count }

func (s WriteSpan) Kind() string {
	if s.PPU.Count > 0 {
		return "PPU_WRITES"
	}
	if s.Program.HasDMA {
		return "IRQ_DMA"
	}
	return "IRQ_REGISTERS"
}

// A guard proves base + displacement + width <= 8192. All summands
// are nonnegative and computed wide, so the tightest limit dominates.
type BaseLimit struct {
	Direct bool
	Index  Reg
	Max    uint32
}

type WriteProof struct {
	Bounds       []BaseLimit
	Accesses     int
	M, X         int // required widths, zero when no live-width register is written
	DMA, PPU     bool
	SourceChecks int
}

// ProveWrites only accepts consecutive, previously validated runs in a
// single entry block. It does not move any reads over an intervening op.
// Recheck the next span separately if a preceding load changed its index.
func ProveWrites(spans []WriteSpan) (WriteProof, bool) {
	var p WriteProof
	var changedX, changedY bool
	limit := func(direct bool, index Reg, end uint32) bool {
		if end == 0 || end > 0x2000 || index != "" && index != X && index != Y || (index == X && changedX) || (index == Y && changedY) {
			return false
		}
		if !direct && index == "" {
			return true
		}
		p.SourceChecks++
		for i, b := range p.Bounds {
			if b.Direct == direct && b.Index == index {
				p.Bounds[i].Max = min(b.Max, 0x2000-end)
				return true
			}
		}
		p.Bounds = append(p.Bounds, BaseLimit{direct, index, 0x2000 - end})
		return true
	}
	width := func(r Reg, n int) bool {
		w := &p.M
		if r != A {
			w = &p.X
		}
		if *w != 0 && *w != n {
			return false
		}
		*w = n
		return true
	}
	for _, s := range spans {
		if (s.PPU.Count > 0) == (s.Program.Count > 0) {
			return WriteProof{}, false
		}
		if s.PPU.Count > 0 {
			if len(s.PPU.Writes) == 0 || !width(A, 1) {
				return WriteProof{}, false
			}
			p.PPU = true
			for _, w := range s.PPU.Writes {
				if w.Port == 0 || w.Port > 0x33 || !w.Zero && !limit(s.PPU.Direct, s.PPU.Index, w.Offset+1) {
					return WriteProof{}, false
				}
				p.Accesses++
			}
			continue
		}
		if len(s.Program.Writes) == 0 {
			return WriteProof{}, false
		}
		p.DMA = p.DMA || s.Program.HasDMA
		for _, w := range s.Program.Writes {
			p.Accesses++
			if !programPort(Write{Seg: SegRef{Kind: AbsoluteBank, Offset: w.Address}, Width: w.Width}) || w.Address >= 0x4300 && !s.Program.HasDMA {
				return WriteProof{}, false
			}
			p.PPU = p.PPU || w.Address < 0x4200
			// A plain store reads the whole register and narrows by its
			// decoded bus width. No live CPU width is consulted.
			if w.Load == nil {
				continue
			}
			if !IsGeneralRegister(w.Reg) || !width(w.Reg, w.Width) {
				return WriteProof{}, false
			}
			a := w.Load.Source
			var index Reg
			if a.Index != nil {
				index = *a.Index
			}
			if a.Offset >= 0x2000 || !limit(a.Kind == Direct, index, a.Offset+uint32(w.Width)) {
				return WriteProof{}, false
			}
			changedX = changedX || w.Reg == X
			changedY = changedY || w.Reg == Y
		}
	}
	return p, p.Accesses > 0
}

// RegisterCandidate describes an absolute hardware store, including
// unsupported widths and indexed addresses. Eligibility is separate.
func RegisterCandidate(ops []Op) (string, string) {
	if len(ops) == 0 {
		return "", ""
	}
	w, ok := ops[len(ops)-1].(Write)
	if !ok || w.Seg.Kind != AbsoluteBank {
		return "", ""
	}
	a := w.Seg.Offset
	pass := "REGISTER_STORE"
	switch {
	case a >= 0x4300 && a < 0x4380:
		pass = "DMA_STORE"
	case a >= 0x2100 && a < 0x2140, a >= 0x4207 && a <= 0x420c:
	default:
		return "", ""
	}
	if !programPort(w) {
		return pass, "unsafe_port_or_address"
	}
	return pass, ""
}
