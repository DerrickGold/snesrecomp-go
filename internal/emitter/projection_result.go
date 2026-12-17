package emitter

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Leave every destination and the original packed or native body in
// place. Reuse only exact ordinary transfers, never a polling branch.
func emitProjectionResults(c *codegen.CompactCatalog, f ir.RoutineFlow, order []decoder.DecodeKey, lines map[decoder.DecodeKey][]string, barriers []bool) bool {
	changed := false
	for i, k := range order {
		if barriers[i] {
			continue
		}
		p := f.ProjectionResult(i)
		if p == nil || !ordinaryTransfers(f, i, order, lines[k]) {
			continue
		}
		helper := c.ProjectionResultHelper(p)
		if helper == "" {
			continue
		}
		body := lines[k]
		transfers := body[len(body)-len(f.Blocks[i].Exit.Edges):]
		fast := fmt.Sprintf("if (%s(cpu)) {\n      %s\n    }", helper, strings.Join(transfers, "\n      "))
		lines[k] = append([]string{fast}, body...)
		barriers[i] = true
		changed = true
		c.NoteSemantic("DSP_RESULT", k.PC)
	}
	return changed
}
