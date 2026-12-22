package ir

// RegisterProgram covers a contiguous span within one block. Loads may
// still be separate instructions or already forwarded into a store.
// A nil Load means a store of a constant or the current register value.
type RegisterProgram struct {
	Count  int
	Writes []RegisterStore
	HasDMA bool
}

type RegisterStore struct {
	Address  uint32
	Width    int
	Reg      Reg
	Load     *RegisterLoad
	Constant uint32
}

type RegisterLoad struct {
	Source SegRef // empty kind for an immediate
	NZ     bool
}

// All addresses go through DB. Exclude display control (callbacks), APU,
// WRAM ports, multiplication and DMA/HDMA starts. The high byte of a word
// must be in the same safe range and, for DMA, the same channel.
func programPort(w Write) bool {
	a := w.Seg.Offset
	if w.Width != 1 && w.Width != 2 || w.Seg != (SegRef{Kind: AbsoluteBank, Offset: a}) || a > 0xffff {
		return false
	}
	end := a + uint32(w.Width) - 1
	return a >= 0x2101 && end <= 0x2133 || a >= 0x4207 && end <= 0x420a ||
		a >= 0x4300 && end <= 0x437a && a>>4 == end>>4 && end&15 <= 10
}

// Check hardware policy after resolving the SSA and register dependencies.
// The caller must still guard the mapping and live widths before committing.
func programStore(code [][]Op) (RegisterStore, int) {
	f, ok := StoredValueFacts(code)
	if !ok || !programPort(f.Write) {
		return RegisterStore{}, 0
	}
	s := RegisterStore{Reg: f.Reg, Width: f.Write.Width, Address: f.Write.Seg.Offset}
	if f.Immediate {
		if f.Literal.Value >= 1<<(8*s.Width) {
			return RegisterStore{}, 0
		}
		s.Constant = f.Literal.Value
	}
	if f.Loaded {
		r := f.Load.Read
		if !f.Immediate && !registerSource(r) {
			return RegisterStore{}, 0
		}
		s.Load = &RegisterLoad{Source: r.Seg, NZ: f.Load.NZ}
	}
	return s, f.Count
}

func registerSource(r Read) bool {
	a := r.Seg
	return r.SitePC == 0 && r.SiteParameter == nil && a.Bank == nil && a.AddressParameter == nil &&
		(a.Kind == Direct && a.Offset < 0x100 || (a.Kind == WorkRAM || a.Kind == AbsoluteBank) && a.Offset < 0x2000) &&
		(a.Index == nil || *a.Index == X || *a.Index == Y)
}

// PlanRegisterProgram never crosses a control edge or includes a transfer
// start. When an index changes, a later indexed source needs a new guard.
// Splitting there keeps every guard valid at the start of its span.
func PlanRegisterProgram(code [][]Op, dma, registers bool) (best RegisterProgram) {
	var p RegisterProgram
	var m, x, channelBytes int
	var wroteX, wroteY bool
	for len(code) > 0 {
		s, n := programStore(code)
		if n == 0 {
			break
		}
		if s.Address >= 0x4300 {
			if !dma {
				break
			}
			channelBytes += s.Width
			p.HasDMA = true
		}
		if s.Load != nil {
			idx := s.Load.Source.Index
			if idx != nil && (*idx == X && wroteX || *idx == Y && wroteY) {
				break
			}
			wroteX, wroteY = wroteX || s.Reg == X, wroteY || s.Reg == Y
		}
		if s.Reg != "" {
			mode := &m
			if s.Reg != A {
				mode = &x
			}
			if *mode != 0 && *mode != s.Width {
				break
			}
			*mode = s.Width
		}
		p.Count += n
		p.Writes = append(p.Writes, s)
		code = code[n:]
		// A pair of writes to one latch is useful even with no loads.
		repeated := len(p.Writes) == 2 && p.Writes[0].Address == s.Address
		if len(p.Writes) >= 2 && (channelBytes >= 2 || !p.HasDMA && registers && (len(p.Writes) >= 3 || repeated)) {
			best = p
		}
	}
	return best
}

// InterruptClosure is a selection hint only. A reached body may also
// have ordinary callers. No width, register value or ownership is inferred.
func InterruptClosure(roots map[uint32]InterruptRoot, edges map[uint32][]uint32) map[uint32]bool {
	seen := make(map[uint32]bool)
	var todo []uint32
	for pc, k := range roots {
		if k != NoInterrupt {
			todo = append(todo, pc)
		}
	}
	for len(todo) > 0 {
		pc := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[pc] {
			continue
		}
		seen[pc] = true
		todo = append(todo, edges[pc]...)
	}
	return seen
}
