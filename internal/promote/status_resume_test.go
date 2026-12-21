package promote

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestStatusPullRequiresLocalResume(t *testing.T) {
	b := Block{Code: []Instr{{Ops: []ir.Op{ir.PullReg{Reg: ir.P}}}}}
	for _, edges := range [][]Edge{nil, {{Target: -1}}, {{Target: 1}, {Target: 2}}} {
		b.Next = edges
		if got := b.unsupported(); got != "status_resume" {
			t.Errorf("edges %+v: %q", edges, got)
		}
	}
	b.Next = []Edge{{Target: 1}}
	if got := b.unsupported(); got != "" {
		t.Errorf("lost local continuation: %s", got)
	}
	b.Code[0].Ops = []ir.Op{ir.PullReg{Reg: ir.A}}
	b.Next = []Edge{{Target: -1}}
	if got := b.unsupported(); got != "" {
		t.Errorf("unrelated pull: %s", got)
	}
}
