package emitter

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestPackedFlowRechecksLowering(t *testing.T) {
	for _, mode := range []string{"plain", "poll", "extra landing", "reversed flag", "hot block", "fall through"} {
		t.Run(mode, func(t *testing.T) {
			f, order, lines := decisionExample(1, 1)
			// Replace the second decision with an ordinary block which
			// rejoins the first decision's taken branch.
			second := &f.Blocks[1]
			second.Instructions = second.Instructions[:1]
			second.Exit.Edges = []ir.FlowEdge{f.Blocks[0].Exit.Edges[1]}
			second.Exit.Edges[0].Kind = ir.FlowJump
			second.Instructions = append(second.Instructions, []ir.Op{ir.Goto{}})
			lines[order[1]] = []string{lines[order[1]][0], "goto " + label(order[3]) + ";"}
			native := map[uint32]struct{}{0: {}}
			switch mode {
			case "poll":
				lines[order[1]][0] = "poll_for_event(cpu);"
			case "extra landing":
				lines[order[4]] = []string{"goto " + label(order[1]) + ";"}
			case "reversed flag":
				lines[order[0]][1] = strings.Replace(lines[order[0]][1], "== 1", "== 0", 1)
			case "hot block":
				native[order[1].PC] = struct{}{}
			case "fall through":
				lines[order[0]] = lines[order[0]][:2]
			}
			c := codegen.NewProfiledCompactCatalog(native)
			c.PackedFlow = true
			result := packLocalFlow(c, f, order, lines)
			if mode == "plain" {
				if len(result) != len(order)-1 || !strings.Contains(lines[order[0]][1], "packed local flow") {
					t.Fatal("expected private branch")
				}
			} else if len(result) != len(order) {
				t.Fatal("removed a protected block")
			}
		})
	}
}
