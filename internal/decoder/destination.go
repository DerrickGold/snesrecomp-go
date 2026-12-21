package decoder

import (
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// DestinationPrefix is deliberately diagnostic. Look only within one
// mapped bank and never interpret through a change of decoding context.
func DestinationPrefix(code *rom.CodeMap, image rom.Image, regions []DataRegion, pc uint32, m, x uint8) ([]string, string) {
	bank, at := byte(pc>>16), uint16(pc)
	var names []string
	for len(names) < 4 {
		if !code.Contains(image, bank, at) {
			return names, "unmapped"
		}
		if inDataRegion(regions, bank, at) {
			return names, "data"
		}
		if mappedPadding(code, image, bank, at) {
			return names, "padding"
		}
		ins := decodeCandidate(code, image, bank, at, m, x)
		if ins == nil || ins.Length == 0 || ins.WrappedFetch {
			return names, "invalid"
		}
		for j := uint8(1); j < ins.Length; j++ {
			if inDataRegion(regions, bank, at+uint16(j)) {
				return names, "data"
			}
		}
		names = append(names, ins.Mnemonic)
		switch ins.Mnemonic {
		case "RTS", "RTL", "RTI":
			return names, "return"
		case "JMP", "JML", "JSR", "JSL", "BRA", "BRL", "BNE", "BEQ", "BCC", "BCS", "BMI", "BPL", "BVS", "BVC":
			return names, "transfer"
		case "SEP", "REP", "PLP", "XCE":
			return names, "width"
		case "BRK", "STP", "COP", "WAI":
			return names, "trap-or-wait"
		}
		if uint32(at)+uint32(ins.Length) > 0xffff {
			return names, "bank-end"
		}
		at += uint16(ins.Length)
	}
	return names, "prefix"
}
