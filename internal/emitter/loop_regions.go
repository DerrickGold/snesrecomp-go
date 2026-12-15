package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

func loopUnit(f ir.RoutineFlow, order []decoder.DecodeKey, decoded *cfg.Graph, options FunctionOptions) *regions.Unit {
	key := func(k decoder.DecodeKey) ir.HandlerKey { return ir.HandlerKey{Address: k.PC, M: k.M, X: k.X} }
	u := &regions.Unit{Key: key(decoded.Entry), Entry: f.Entry, Blocks: make([]regions.Block, len(f.Blocks))}
	switch {
	case options.HLEFunctionIf.Function != "":
		u.Boundary = "conditional_hook"
	case options.TailCallPC != nil:
		u.Boundary = "configured_tail"
	case options.EntrySOffset != 0:
		u.Boundary = "entry_stack_offset"
	}
	blocked := stateBarriers(f, order, decoded, nil, options)
	for i, b := range f.Blocks {
		k := order[i]
		raw := decoded.Blocks[k]
		r := &u.Blocks[i]
		r.StateBarrier = blocked[i]
		r.Start, r.Last = key(k), key(raw.Last().Key)
		r.PStack, r.PDepth = k.PStack, k.PDepth
		r.Exit, r.Body = b.Exit, b.Instructions
		if b.Exit.Call != nil && options.Codegen != nil {
			if _, forced := options.Codegen.ForceVariantAt[r.Last.Address]; forced {
				r.Boundary = "configured_call_width"
			}
		}
		// Only a real JMP (abs,X) keeps the current activation. Other
		// opaque edges include return tables, hooks and computed calls.
		last := raw.Last().Instruction
		r.IndexedTail = last.Opcode == 0x7c && len(last.DispatchEntries) > 0 && last.NativeReturnTable == nil
		for _, op := range raw.Instructions {
			pc := op.Instruction.Address
			r.PCs = append(r.PCs, pc)
			if _, hook := options.Decode.HLEEntryPCs[uint16(pc)]; hook || options.HLEDispatch[uint16(pc)] != "" || options.Decode.HLEDispatch[uint16(pc)] != "" {
				r.Boundary = "hook"
			}
		}
	}
	return u
}
