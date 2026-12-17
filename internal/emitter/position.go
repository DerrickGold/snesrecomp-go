package emitter

import (
	"fmt"
	"regexp"
	"strconv"

	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
)

// Host callbacks ask for the guest's position, which is the PC of the block
// that ran last. The blocks a promoted build cuts off for its own use have to
// report the natural block they belong to.

var blockPosition = regexp.MustCompile(`(?m)^(  L_([0-9A-F]{4})_M([01])X([01]):\n)((?:    (?:if \(sr_compact_|\{ int _cb = sr_compact_callback_).*\n)*    (?:cpu_trace_block\(cpu, |sr_compact_run_block\(cpu, \w+, )0x)([0-9a-fA-F]{6})`)

// reportLeads fixes the positions in a function's text. For the promoted-body
// check it also marks the widths each block was decoded at.
func reportLeads(source string, g *cfg.Graph, widths bool) string {
	return blockPosition.ReplaceAllStringFunc(source, func(text string) string {
		p := blockPosition.FindStringSubmatch(text)
		pc, _ := strconv.ParseUint(p[6], 16, 32)
		if uint16(pc) != parseHex16(p[2]) {
			return text
		}
		b := blockAt(g, uint32(pc), p[3][0]-'0', p[4][0]-'0')
		if b == nil {
			return text
		}
		mark := ""
		if widths {
			mark = fmt.Sprintf("    SR_BLOCK_WIDTHS(cpu, %s, %s);\n", p[3], p[4])
		}
		return p[1] + mark + p[5] + fmt.Sprintf("%06X", b.Lead)
	})
}

func parseHex16(text string) uint16 {
	v, _ := strconv.ParseUint(text, 16, 16)
	return uint16(v)
}

func blockAt(g *cfg.Graph, pc uint32, m, x uint8) *cfg.Block {
	for _, key := range g.Order {
		if key.PC&0xffffff == pc && key.M&1 == m && key.X&1 == x {
			return g.Blocks[key]
		}
	}
	return nil
}
