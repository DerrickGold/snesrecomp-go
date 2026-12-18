// Package launch finds candidate Super FX program roots in a headerless
// cartridge. Its 65816 instruction windows are evidence for analysis, never
// a proof of reachability or a reason to remove a dispatch guard.
package launch

import (
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// Candidate describes one site. Several sites may select the same entry.
// Offsets count bytes in the ROM, even when the CPU executes a copy in RAM.
// Entry and Wrapper are 24-bit addresses on the GSU and CPU respectively.
type Candidate struct {
	Entry        uint32 `json:"entry"`
	Offset       int    `json:"offset"`        // first immediate load
	LaunchOffset int    `json:"launch_offset"` // store writing R15 high
	Reason       string `json:"reason"`
	Wrapper      uint32 `json:"wrapper,omitempty"`
	CopyOffset   *int   `json:"copy_offset,omitempty"` // LDX of the inferred copy loop
}

type relocation struct {
	site, source, size, dest int
}

// cpuROM accepts a single 65816 ROM window, without guessing mirroring of
// ROM images smaller than the complete board address space.
func cpuROM(addr uint32) (int, bool) {
	if addr&0x400000 != 0 {
		return 0, false
	}
	pos, err := rom.LoROMOffset(byte(addr>>16), uint16(addr))
	return pos, err == nil
}

// Include the low WRAM mirrors when checking for competing copies.
func wram(addr uint32) (int, bool) {
	switch {
	case addr>>16 == 0x7e || addr>>16 == 0x7f:
		return int(addr & 0x1ffff), true
	case addr&0x400000 == 0 && uint16(addr) < 0x2000:
		return int(uint16(addr)), true
	default:
		return 0, false
	}
}

// Look for LDX #last / LDA long,X / STA long,X / DEX / BPL back to LDA.
// Both copies and launch sites assume A8 and X/Y16. Negative initial
// indexes, transfers spanning banks, and truncated sources are excluded.
func relocations(image []byte) []relocation {
	var result []relocation
	for at, op := range image {
		if op != 0xa2 || at+3 >= len(image) || image[at+3] != 0xbf {
			continue
		}
		w := local(image, at)
		x, ld, st, dex, br := w.next(), w.next(), w.next(), w.next(), w.next()
		if x == nil || ld == nil || st == nil || dex == nil || br == nil ||
			st.Opcode != 0x9f || dex.Opcode != 0xca || br.Opcode != 0x10 ||
			br.Operand != uint32(uint16(at+3)) || x.Operand >= 0x8000 {
			continue
		}
		src, sourceROM := cpuROM(ld.Operand)
		dest, startRAM := wram(st.Operand)
		_, endRAM := wram(st.Operand + x.Operand)
		if !sourceROM || !startRAM || !endRAM || src+int(x.Operand) >= len(image) ||
			uint32(uint16(ld.Operand))+x.Operand > 0xffff || uint32(uint16(st.Operand))+x.Operand > 0xffff {
			continue
		}
		result = append(result, relocation{at, src, int(x.Operand) + 1, dest})
	}
	return result
}

type window struct {
	image []byte
	pos   int
}

// Limit instruction reads to the image, the current bank and, for WRAM,
// the actual range of bytes installed by the copy.
func local(image []byte, pos int) window {
	return window{image[:min(len(image), (pos|0x7fff)+1)], pos}
}

func (w *window) next() *cpu65816.Instruction {
	if w.pos >= len(w.image) {
		return nil
	}
	ins, err := cpu65816.Decode(w.image, w.pos, uint16(w.pos), 0, 1, 0)
	if err != nil || ins == nil {
		return nil
	}
	w.pos += int(ins.Length)
	return ins
}

func wrapper(image []byte, copies []relocation, c *Candidate) (window, bool) {
	if pos, ok := cpuROM(c.Wrapper); ok && pos < len(image) {
		return local(image, pos), true
	}
	addr, ok := wram(c.Wrapper)
	if !ok {
		return window{}, false
	}
	var body window
	// Stop at the first possible overwrite of the selected wrapper.
	available := len(image)
	if c.Wrapper&0x400000 == 0 {
		available = min(available, 0x2000-addr) // mirror ends before the I/O region
	}
	for _, r := range copies {
		offset := addr - r.dest
		if offset < 0 {
			available = min(available, -offset)
			continue
		}
		if offset >= r.size {
			continue
		}
		if c.CopyOffset != nil {
			return window{}, false // competing sources
		}
		c.CopyOffset = &r.site
		available = min(available, r.size-offset)
		body.pos = r.source + offset
	}
	body.image = image[:body.pos+available]
	return body, c.CopyOffset != nil
}

const (
	pbr  = 0x3034
	scmr = 0x303a
	r15  = 0x301e
)

func mmio(ins *cpu65816.Instruction, register uint16) bool {
	// Absolute stores are conditional on DB being a system bank.
	return ins != nil && (ins.Mode == cpu65816.ABS || ins.Mode == cpu65816.LONG) &&
		ins.Operand&0x400000 == 0 && uint16(ins.Operand) == register
}

// Resolve a literal bank and X/Y argument. Follow at most one long call
// or tail jump. After PBR, permit only straight-line setup that preserves
// the PC argument and register widths, with no additional device stores.
func find(image []byte, copies []relocation, c *Candidate) bool {
	w := local(image, c.Offset)
	a, index := w.next(), w.next()
	if a == nil || index == nil {
		return false
	}
	if index.Opcode == 0xa9 {
		a, index = index, a
	}
	if a.Opcode != 0xa9 || (index.Opcode != 0xa2 && index.Opcode != 0xa0) {
		return false
	}
	bank := a.Operand & 0x7f
	if bank >= 0x60 {
		return false // no static ROM mapping
	}
	c.Entry = bank<<16 | index.Operand
	store := "STX"
	if index.Opcode == 0xa0 {
		store = "STY"
	}
	c.Reason = "inline PBR and R15 stores"
	start := w.next()
	if start == nil {
		return false
	}
	if start.Mode == cpu65816.LONG && (start.Mnemonic == "JSL" || start.Mnemonic == "JMP") {
		c.Wrapper = start.Operand
		var ok bool
		w, ok = wrapper(image, copies, c)
		if !ok {
			return false
		}
		c.Reason = "PBR and R15 stores in ROM wrapper"
		if c.CopyOffset != nil {
			c.Reason = "PBR and R15 stores in copied WRAM wrapper"
		}
		start = w.next()
	}
	if !mmio(start, pbr) || start.Mnemonic != "STA" {
		return false
	}
	prev := start
	for n := 0; n < 16; n++ {
		at := w.pos
		ins := w.next()
		if ins == nil {
			return false
		}
		switch ins.Mnemonic {
		case store:
			if !mmio(ins, r15) {
				return false
			}
			c.LaunchOffset = at
			return true
		case "STA":
			if !mmio(ins, scmr) {
				return false
			}
		case "LDA", "ORA", "AND":
			if ins.Mode != cpu65816.IMM && ins.Mode != cpu65816.ABS {
				return false
			}
		case "PHA":
			// Accept an explicit DB change only to a known system bank.
			// The matching PLB must consume the byte just pushed.
			if prev.Mnemonic != "LDA" || prev.Mode != cpu65816.IMM || prev.Operand&0x40 != 0 {
				return false
			}
			if pop := w.next(); pop == nil || pop.Mnemonic != "PLB" {
				return false
			}
		case "PHB", "NOP":
		default:
			return false
		}
		prev = ins
	}
	return false
}

// Discover returns candidate sites in ascending evidence order. The scan
// can match data, assumes native A8/X16 and cannot see computed entry
// points, arbitrary register setup or self-modification. A consumer must
// independently validate every GSU target and retain unknown-target traps.
func Discover(image []byte) []Candidate {
	copies := relocations(image)
	var result []Candidate
	for at, op := range image {
		if at+5 > len(image) {
			break
		}
		switch op {
		case 0xa9:
			if image[at+2] != 0xa2 && image[at+2] != 0xa0 {
				continue
			}
		case 0xa2, 0xa0:
			if image[at+3] != 0xa9 {
				continue
			}
		default:
			continue
		}
		c := Candidate{Offset: at}
		if find(image, copies, &c) {
			result = append(result, c)
		}
	}
	return result
}
