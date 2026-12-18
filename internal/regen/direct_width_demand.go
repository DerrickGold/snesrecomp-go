package regen

import (
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
)

// uncertainWidths marks the decoded sites at which a caller may have a
// different live status. The decoder must choose instruction lengths even
// when PLP has an unknown stack source or an indirect callee changes P.
// Do not use that choice to discard widths at subsequent direct transfers.
//
// This is a guard on speculative discovery, not an interprocedural proof.
// It assumes the declared entry widths and the decoder's direct-call exit
// summaries. Unseen callers can still require additional configured roots.
func uncertainWidths(g *decoder.Graph) map[decoder.DecodeKey]uint8 {
	const both = 0x30 // M and X in the processor status register
	var unknown map[decoder.DecodeKey]uint8
	var work []decoder.DecodeKey
	spread := func(d *decoder.DecodedInstruction, mask uint8) {
		for _, next := range d.Successors {
			if mask&^unknown[next] == 0 {
				continue
			}
			if unknown == nil {
				unknown = make(map[decoder.DecodeKey]uint8)
			}
			unknown[next] |= mask
			work = append(work, next)
		}
	}

	// Do not assume that PHP/PLP are balanced merely because the decoder
	// saved an M/X pair. Other stack operations can overwrite a saved P.
	for _, d := range g.Instructions {
		i := d.Instruction
		switch {
		case i.Mnemonic == "PLP", i.Mnemonic == "XCE", i.Mnemonic == "BRK", i.Mnemonic == "COP",
			i.Mnemonic == "JSR" && i.Mode == cpu65816.INDIRX, i.DispatchReturn != nil:
			spread(d, both)
		}
	}

	// Join by union. Each site acquires at most two bits, even in cycles.
	for len(work) > 0 {
		key := work[len(work)-1]
		work = work[:len(work)-1]
		d := g.Instructions[key]
		if d == nil {
			continue // sibling or explicit end
		}
		mask := unknown[key]
		switch i := d.Instruction; i.Mnemonic {
		case "REP", "SEP":
			mask &^= uint8(i.Operand)
		case "JSR", "JSL":
			// An exit summary for one width does not cover another.
			mask = both
		}
		spread(d, mask)
	}
	return unknown
}

// widthPreservingTable is restricted to a resolved JMP (abs,X) through
// a word table in the execution bank. This opcode leaves P untouched.
// An open table, a pushed return, or a helper with its own status
// convention must keep its existing dispatch policy.
func widthPreservingTable(i *cpu65816.Instruction) bool {
	return i.Opcode == 0x7c && i.Mnemonic == "JMP" && i.Mode == cpu65816.INDIRX &&
		i.DispatchKind == "short" && i.DispatchIndexReg == "X" && !i.DispatchOpen &&
		i.DispatchReturn == nil && !i.DispatchTerminal && i.DispatchSEP == 0 &&
		(len(i.DispatchTableBase) == 0 ||
			len(i.DispatchTableBase) == 1 && i.DispatchTableBase[0] == uint16(i.Operand))
}
