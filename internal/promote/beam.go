package promote

import (
	"fmt"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Normalize an explicit bus bank only for the typed proof. The runtime
// must check the bank used by the load, including a possibly live DB.
func beamBank(b *Block) string {
	if b.M != 1 || len(b.Code) < 2 || len(b.Code) > 3 || len(b.Code[0].Ops) == 0 {
		return ""
	}
	var ops [3][]ir.Op
	for i, ins := range b.Code {
		ops[i] = ins.Ops
	}
	bank := "db"
	if read, ok := ops[0][0].(ir.Read); ok && read.Seg.Kind == ir.Long {
		if read.Seg.Bank == nil || *read.Seg.Bank&0x40 != 0 {
			return ""
		}
		bank = fmt.Sprintf("0x%02xu", *read.Seg.Bank)
		read.Seg.Kind, read.Seg.Bank = ir.AbsoluteBank, nil
		ops[0] = append([]ir.Op{read}, ops[0][1:]...)
	}
	if !ir.BeamPoll(ops[:len(b.Code)]) {
		return ""
	}
	return bank
}
