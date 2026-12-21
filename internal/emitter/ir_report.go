package emitter

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
)

// One JSON line per block. Capture before rewriting because some passes
// specialize operands in place. Preserve operation tags and SSA IDs.
type irBlock struct {
	Name         string
	Owner, Block decoder.DecodeKey
	Before       json.RawMessage
	After        json.RawMessage `json:",omitempty"`
}
type irInstruction struct {
	PC       uint32
	Mnemonic string
	Ops      []irOperation
}
type irOperation struct {
	Kind   string
	Fields any
}

func snapshotIR(code []instructionIR) (json.RawMessage, error) {
	out := make([]irInstruction, 0, len(code))
	for _, ins := range code {
		r := irInstruction{}
		if d := ins.decoded; d != nil {
			r.PC = d.Key.PC
			if d.Instruction != nil {
				r.Mnemonic = d.Instruction.Mnemonic
			}
		}
		for _, op := range ins.ops {
			r.Ops = append(r.Ops, irOperation{strings.TrimPrefix(fmt.Sprintf("%T", op), "ir."), op})
		}
		out = append(out, r)
	}
	return json.Marshal(out)
}

func recordIR(name string, owner decoder.DecodeKey, order []decoder.DecodeKey, before map[decoder.DecodeKey]json.RawMessage, lowered map[decoder.DecodeKey][]instructionIR) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, key := range order {
		after, err := snapshotIR(lowered[key])
		if err != nil {
			return nil, err
		}
		if bytes.Equal(after, before[key]) {
			after = nil
		}
		if err := enc.Encode(irBlock{name, owner, key, before[key], after}); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}
