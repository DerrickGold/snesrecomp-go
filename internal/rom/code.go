package rom

import "fmt"

// Relocation is an explicit contract that an immutable slice of the input
// is copied verbatim before its first instruction executes. Both addresses
// are CPU bus addresses. Non-code data reads still go to the live bus.
type Relocation struct {
	Source, Destination uint32
	Length              int
}

type codeWindow struct {
	first, last uint32 // last is exclusive
	offset      int
}

// CodeMap is owned by a compilation. It never changes the ROM, its identity
// or the meaning of ordinary data reads. nil keeps the standard ROM layout.
type CodeMap struct {
	windows []codeWindow
	superFX bool
	image   Image
}

// WRAM is visible through several CPU aliases. Conflicting contracts on
// those aliases would assign different ROM bytes to one physical address.
func (w codeWindow) wramStart() uint32 {
	if w.first>>16 == 0x7f {
		return w.first & 0x1ffff
	}
	return w.first & 0xffff
}

func NewCodeMap(image Image, superFX bool, relocations []Relocation) (*CodeMap, error) {
	if superFX {
		if image.Chip() != SuperFX || image[0x7fd6] != 0x13 || len(image) > 2<<20 || len(image)&(len(image)-1) != 0 {
			return nil, fmt.Errorf("--superfx requires a power-of-two type $13 Super FX image up to 2 MiB")
		}
	} else if err := image.ValidateMapping(); err != nil {
		return nil, err
	}
	if !superFX && len(relocations) == 0 {
		return nil, nil
	}
	m := &CodeMap{superFX: superFX, image: image}
	for _, r := range relocations {
		src, dst, n := r.Source, r.Destination, r.Length
		if src > 0xffffff || dst > 0xffffff || n <= 0 || n > 65536-int(uint16(src)) || n > 65536-int(uint16(dst)) {
			return nil, fmt.Errorf("invalid relocation $%06X to $%06X length %d: require positive spans within one bank", src, dst, n)
		}
		bank := byte(dst >> 16)
		if !(bank == 0x7e || bank == 0x7f || bank&0x7f < 0x40 && int(uint16(dst))+n <= 0x2000) {
			return nil, fmt.Errorf("relocation at $%06X must be in WRAM or a low WRAM mirror", dst)
		}
		if src>>16 == 0x7e || src>>16 == 0x7f {
			return nil, fmt.Errorf("relocation source $%06X is WRAM", src)
		}
		offset, err := m.romOffset(image, byte(src>>16), uint16(src))
		end, errEnd := m.romOffset(image, byte(src>>16), uint16(src)+uint16(n-1))
		if err != nil || errEnd != nil || end != offset+n-1 || end >= len(image) {
			return nil, fmt.Errorf("relocation source $%06X + %d outside contiguous ROM", src, n)
		}
		w := codeWindow{first: dst, last: dst + uint32(n), offset: offset}
		for _, other := range m.windows {
			start := max(w.first, other.first)
			if start < min(w.last, other.last) {
				return nil, fmt.Errorf("overlapping code relocations at $%06X", start)
			}
			a, b := w.wramStart(), other.wramStart()
			if max(a, b) < min(a+w.last-w.first, b+other.last-other.first) && w.offset-int(a) != other.offset-int(b) {
				return nil, fmt.Errorf("conflicting WRAM aliases at $%06X and $%06X", w.first, other.first)
			}
		}
		m.windows = append(m.windows, w)
	}
	return m, nil
}

func (m *CodeMap) romOffset(image Image, bank byte, pc uint16) (int, error) {
	if m == nil || !m.superFX {
		return image.Offset(bank, pc)
	}
	bank &= 0x7f
	switch {
	case bank < 0x40 && pc >= 0x8000:
		return (int(bank)*32768 + int(pc&32767)) & (len(m.image) - 1), nil
	case bank >= 0x40 && bank < 0x60:
		return (int(bank)*65536 + int(pc)) & (len(m.image) - 1), nil
	default:
		return 0, fmt.Errorf("$%02X:%04X is outside Super FX ROM", bank, pc)
	}
}

// Relocated reports whether pc executes inside an explicitly copied code
// window. The source and any undeclared CPU aliases are separate entries.
func (m *CodeMap) Relocated(pc uint32) bool {
	if m != nil {
		for _, w := range m.windows {
			if pc >= w.first && pc < w.last {
				return true
			}
		}
	}
	return false
}

// Offset locates an instruction or embedded table at its execution address.
func (m *CodeMap) Offset(image Image, bank byte, pc uint16) (int, error) {
	if m != nil {
		address := uint32(bank)<<16 | uint32(pc)
		for _, w := range m.windows {
			if address >= w.first && address < w.last {
				return w.offset + int(address-w.first), nil
			}
		}
		if bank == 0x7e || bank == 0x7f {
			return 0, fmt.Errorf("unmapped WRAM code at $%06X", address)
		}
	}
	return m.romOffset(image, bank, pc)
}

func (m *CodeMap) Contains(image Image, bank byte, pc uint16) bool {
	offset, err := m.Offset(image, bank, pc)
	return err == nil && offset >= 0 && offset < len(image)
}

// Contiguous rejects a partially declared instruction or table word. Never
// read bytes beyond the last byte actually copied into the execution bank.
func (m *CodeMap) Contiguous(image Image, bank byte, pc uint16, offset, n int) bool {
	if offset < 0 || n < 1 || n > len(image)-offset {
		return false
	}
	if m == nil || n == 1 {
		return true
	}
	if n > 65536-int(pc) {
		return false
	}
	for i := 1; i < n; i++ {
		at, err := m.Offset(image, bank, pc+uint16(i))
		if err != nil || at != offset+i {
			return false
		}
	}
	return true
}

// ValidTarget also serves the emitter where the raw image is not available.
func (m *CodeMap) ValidTarget(address uint32) bool {
	return m.Contains(m.image, byte(address>>16), uint16(address))
}
