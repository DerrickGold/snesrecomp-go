package emitter

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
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

// Match only the standalone entries produced by emitBlockStatements and
// CompactRun. Consume comments, quoted text and continued lines as units
// so a specimen inside one cannot be mistaken for an executable head.
var literalClockPosition = regexp.MustCompile(`(?ms)/\*.*?\*/|//(?:[^\\\n]|\\.)*|"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|\\\n(?:[^\\\n]|\\.)*|^    (?:cpu_trace_block\(cpu, 0x[0-9A-F]{6}|sr_compact_run_block\(cpu, sr_compact_sequence_[0-9a-f]{24}, 0x[0-9A-F]{6}u)\);$`)

// A window already takes a token. Match just the negated call with the
// exact generated operands, inside either arm of a branch. Keep directives
// and the same comments, continuations and quoted text opaque.
var literalWindowPosition = regexp.MustCompile(literalClockPosition.String() +
	`|^#(?:[^\\\n]|\\.)*|!sr_clock_window_(?:open\(real, 0x[0-9a-f]{6}u, &window\)|next\(&window, 0x[0-9a-f]{6}u, [0-3]u, )`)

// ClockPositions decorates the final literal operands without changing
// the block identities used for outlining, sharing or dispatch. Dynamic
// positions, packed interiors and PCs without a hint keep the normal hook.
func ClockPositions(source string, tags map[uint32]uint8) string {
	return GuardedClockPositions(source, tags, nil)
}

// GuardedClockPositions uses the live state before the first access. Never
// apply an entry-state predicate to a window that has private CPU locals.
func GuardedClockPositions(source string, tags map[uint32]uint8, guards map[uint32]ir.ClockGuard) string {
	if len(tags) == 0 {
		return source
	}
	positions := literalClockPosition
	if strings.Contains(source, "sr_clock_window_") {
		positions = literalWindowPosition
	}
	return positions.ReplaceAllStringFunc(source, func(line string) string {
		window := strings.HasPrefix(line, "!sr_clock_window_")
		if !window && !strings.HasPrefix(line, "    ") {
			return line
		}
		at := strings.LastIndex(line, "0x")
		pc, err := strconv.ParseUint(line[at+2:at+8], 16, 24)
		if err != nil || tags[uint32(pc)] == 0 {
			return line
		}
		token := uint32(pc) | uint32(tags[uint32(pc)])<<24
		if window {
			return line[:at] + fmt.Sprintf("0x%08X", token) + line[at+8:]
		}
		open := strings.IndexByte(line, '(')
		operand := fmt.Sprintf("0x%08Xu", token)
		if g := guards[uint32(pc)]; g.Inputs != 0 && token>>31 != 0 {
			operand = codegen.GuardedClockToken(g.Inputs, operand, fmt.Sprintf("%du", g.Limit))
		}
		return line[:open] + "_clocked" + line[open:at] + operand + ");"
	})
}
