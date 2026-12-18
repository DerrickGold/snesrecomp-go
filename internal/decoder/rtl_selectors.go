package decoder

import "github.com/DerrickGold/snesrecomp-go/internal/rom"

// RTLSelectorFact pairs a literal caller with an independently decoded
// arithmetic dispatcher. X is 16-bit on entry and restored before RTL.
type RTLSelectorFact struct {
	entry    uint32
	table    uint32
	selector uint8
	call     bool
	site     DecodeKey
}

// RTLSelectorFacts records only adjacent LDA #byte / JSL pairs. An entry
// reached through another path does not imply any additional selectors.
func RTLSelectorFacts(g *Graph, options Options, dispatchBank bool) []RTLSelectorFact {
	var facts []RTLSelectorFact
	for _, key := range g.Order {
		if key.M != 1 || key.X != 0 || g.Instructions[key].Instruction.Opcode != 0xa9 {
			continue
		}
		var a [2]uint32
		if _, ok := rtlSequence(g, key, options, []byte{0xa9, 0x22}, a[:]); ok {
			facts = append(facts, RTLSelectorFact{entry: a[1], selector: byte(a[0]), call: true})
		}
	}
	if !dispatchBank || g.Entry.M != 1 || g.Entry.X != 0 {
		return facts
	}
	head, ok := rtlSelectorEntry(g)
	if !ok {
		return facts
	}
	ops := [...]byte{
		0x86, 0xe2, 0x8d, 0x0a, 0x18, 0x6d, 0xaa, // STX dp / SEP / STA temp / ASL / CLC / ADC temp / TAX
		0xbf, 0x48, 0xc2, 0xbf, 0x3a, 0x48, // LDA.l bank,X / PHA / REP / LDA.l word,X / DEC / PHA
		0xe2, 0xc2, 0xa6, 0x6b, // SEP / REP / LDX dp / RTL
	}
	var a [len(ops)]uint32
	rtl, ok := rtlSequence(g, head, options, ops[:], a[:])
	if !ok || rtl.M != 1 || rtl.X != 0 || a[1] != 0x30 || a[2] != a[5] || a[7] != a[10]+2 ||
		a[9] != 0x20 || a[13] != 0x20 || a[14] != 0x10 || a[15] != a[0] ||
		nativeReturnBlocked(g.Entry.PC, rtl.PC, options) {
		return facts
	}
	return append(facts, RTLSelectorFact{entry: g.Entry.PC, table: a[10], site: rtl})
}

// Permit a guard before selector arithmetic only along a decoded path that
// saves and restores A without changing widths, stack depth or memory.
func rtlSelectorEntry(g *Graph) (DecodeKey, bool) {
	key := g.Entry
	for step := 0; step < 16; step++ {
		d := g.Instructions[key]
		if d == nil || key.M != 1 || key.X != 0 || key.PC>>16 != g.Entry.PC>>16 {
			break
		}
		op := d.Instruction.Opcode
		if step == 0 {
			if op == 0x86 {
				return key, true
			}
			if op != 0x48 {
				break
			}
		} else {
			switch op {
			case 0xad, 0xa5, 0x29, 0x89, 0xc9, 0x2c, 0x24, 0xf0, 0xd0, 0x68: // reads, tests, BEQ/BNE and PLA
			default:
				return DecodeKey{}, false
			}
		}
		if len(d.Successors) == 0 || d.Successors[0].PC != key.PC+uint32(d.Instruction.Length) {
			break
		}
		key = d.Successors[0]
		if op == 0x68 {
			return key, true
		}
	}
	return DecodeKey{}, false
}

// RTLSelectorTargets evaluates ASL/CLC/ADC on the binary 8-bit path only.
// No table extent, stride or interpolation between observed literals is
// assumed. D, DB, stack aliases and non-literal inputs remain live at runtime.
func RTLSelectorTargets(image rom.Image, facts []RTLSelectorFact, options Options) []Variant {
	tables := map[uint32]uint32{}
	for _, f := range facts {
		if !f.call {
			tables[f.entry] = f.table
		}
	}
	handlers := map[uint32]bool{}
	for _, f := range facts {
		table, ok := tables[f.entry]
		if !f.call || !ok {
			continue
		}
		index := (f.selector << 1) + f.selector
		pc := table + uint32(index)
		if (pc+2)>>16 != table>>16 {
			continue
		}
		bank, at := byte(pc>>16), uint16(pc)
		offset, err := options.Code.Offset(image, bank, at)
		if err != nil || !options.Code.Contiguous(image, bank, at, offset, 3) {
			continue
		}
		record := image[offset : offset+3]
		addr := Address24(record[2], uint16(record[0])|uint16(record[1])<<8)
		if addr != 0 && options.Code.Contains(image, record[2], uint16(addr)) && !nativeReturnBlocked(addr, addr, options) {
			handlers[addr] = true
		}
	}
	var roots []Variant
	for _, address := range sortedAddresses(handlers) {
		roots = append(roots, Variant{Address: address, M: 1, X: 0})
	}
	return roots
}
