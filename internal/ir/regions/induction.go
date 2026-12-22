package regions

import (
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/value"
)

// proveInduction is shared by algorithm discovery and the two lowering
// paths. It proves the arithmetic only, conditional on the generated entry
// guard. Callers separately check the exact backedge, flag producer, index
// preservation and width on each path. No profiling data enters this proof.
func proveInduction(r ir.Reg, x uint8, step int, compare bool, stop uint32, flag ir.Reg) (*Induction, string) {
	limit := value.Mask(ir.RegisterWidth(ir.X, 0, x))
	if x > 1 || (r != ir.X && r != ir.Y) || step == 0 || step > int(limit) || step < -int(limit) {
		return nil, "step-range"
	}
	ind := &Induction{Reg: r, Stride: 1}
	switch {
	case compare && step > 0 && stop > 0 && stop <= limit:
		d := uint32(step)
		switch flag {
		case ir.ZF:
			if d > stop || d&(d-1) != 0 {
				return nil, "equality-stride"
			}
			ind.Min, ind.Max, ind.Stride = stop%d, stop-d, d
		case ir.C:
			if stop-1+d > limit {
				return nil, "wrap"
			}
			ind.Max = stop - 1
		default:
			return nil, "compare-flag"
		}
	case !compare && step < 0 && flag == ir.N && uint32(-step) <= limit/2+1:
		ind.Max = limit / 2
	case !compare && step < 0 && flag == ir.ZF:
		d := uint32(-step)
		if d&(d-1) != 0 {
			return nil, "descending-stride"
		}
		ind.Min, ind.Max, ind.Stride = d, limit, d
	default:
		return nil, "termination"
	}

	return ind, ""
}
