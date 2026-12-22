package regions

import (
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"testing"
)

func TestRegionRoundsRevisitProducer(t *testing.T) {
	assign := func(r ir.Reg, src ir.Op) []ir.Op { return []ir.Op{src, ir.WriteReg{Reg: r, Width: 2}} }
	k := ir.ConstI{Width: 2}
	plan := func(rounds, restart bool) *StatePlan {
		p := &StatePlan{}
		if restart {
			p.Recovery = &RecoveryPlan{Restarts: map[int]int{1: 2}}
		}
		for i, body := range [][][]ir.Op{
			{assign(ir.X, k)},
			{assign(ir.Y, ir.ReadReg{Reg: ir.X})},
			{assign(ir.X, k), assign(ir.Y, k)},
		} {
			b := StateNode{Body: body, Next: i + 1, Taken: Retry}
			if i == 2 {
				b.Next = Leave
			}
			for _, ins := range body {
				e, ok := ir.RegionInstruction(ins, 0, 0)
				if !ok {
					t.Fatal(ins)
				}
				b.effects = append(b.effects, e)
			}
			p.Blocks = append(p.Blocks, b)
		}
		p.solveStateRounds(rounds)
		return p
	}
	first, all, restart := plan(false, false), plan(true, false), plan(true, true)
	if len(first.Blocks[0].Body[0]) == 0 || len(all.Blocks[0].Body[0]) != 0 || len(restart.Blocks[0].Body[0]) == 0 {
		t.Fatal("wrong predecessor liveness")
	}
	if first.Outputs != all.Outputs || len(all.Blocks[2].Body[0]) == 0 || len(all.Blocks[2].Body[1]) == 0 {
		t.Fatal("lost exit state")
	}
}
