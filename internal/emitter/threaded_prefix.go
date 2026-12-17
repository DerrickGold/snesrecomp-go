package emitter

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Keep the original labels for externally visible entries, guard failures,
// hooks and backedges. A return to the root falls through to its original
// body instead of immediately trying the failed guard again.
func emitThreadedPrefix(c *codegen.CompactCatalog, f ir.RoutineFlow, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string, barriers []bool) bool {
	p := f.ThreadedPrefix()
	if p == nil {
		return false
	}
	for _, i := range p.Members {
		if barriers[i] || !ordinaryTransfers(f, i, order, lines[order[i]]) {
			return false
		}
	}
	k := order[f.Entry]
	helper := c.ThreadedPrefixHelper(p, k.M, k.X)
	if helper == "" {
		return false
	}
	var b strings.Builder
	fmt.Fprintf(&b, "switch (%s(cpu)) {", helper)
	seen := make(map[int]bool)
	for _, list := range [][]int{p.Members, p.Exits} {
		for _, i := range list {
			barriers[i] = true
			if i != f.Entry && !seen[i] {
				fmt.Fprintf(&b, "\n      case %d: goto %s;", i, label(order[i]))
				seen[i] = true
			}
		}
	}
	b.WriteString("\n      default: break;\n    }")
	lines[k] = append([]string{b.String()}, lines[k]...)
	c.NoteSemantic("THREADED_PREFIX", k.PC)
	return true
}
