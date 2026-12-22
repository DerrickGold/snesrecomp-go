package emitter

import (
	"fmt"

	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// A local def-use contract, not a callee summary or a guessed entry kind:
// pull a word, set S using a DIFFERENT register, push the unchanged word, RTS.
// The runtime witnesses that the pull actually came from this immediate
// call's incoming frame. All guest instructions still execute normally.
// One basic block is essential: no entry/branch may bypass the witness.
type returnWordShuttle struct {
	pull, push int
	register   string
	widthFlag  string
	stores     []ir.Write
}

func findReturnWordShuttle(block *cfg.Block, options FunctionOptions) *returnWordShuttle {
	ins := block.Instructions
	if len(ins) < 4 || options.TailCallPC != nil || options.HLEFunction != "" || options.HLESPCUpload {
		return nil
	}
	last := ins[len(ins)-1].Instruction
	if last.DispatchKind != "" || last.DispatchEntries != nil {
		return nil
	}
	push := len(ins) - 2
	// Permit only a bounded suffix of stores with a runtime WRAM/disjointness
	// guard. No call, branch, flag/register write, MMIO assumption, or alias
	// assumption is allowed between the saved word and its final consumption.
	var stores []ir.Write
	for push >= 0 && len(stores) < 4 {
		store, ok := ir.FixedZeroStore(instructionOps(ins[push]))
		if !ok {
			break
		}
		stores = append(stores, store)
		push--
	}
	if push < 2 {
		return nil
	}
	pull := push - 2
	reg, ok := ir.ReturnWordRegister(instructionOps(ins[pull]), instructionOps(ins[pull+1]), instructionOps(ins[push]), instructionOps(ins[len(ins)-1]))
	if !ok {
		return nil
	}
	r := &returnWordShuttle{pull: pull, push: push, widthFlag: "x", register: string(reg), stores: stores}
	if reg == ir.A {
		r.widthFlag = "m"
	}
	for _, d := range ins[pull:] {
		i := d.Instruction
		if d.Key.X != 0 || (r.register == "A" && d.Key.M != 0) || i.DispatchKind != "" || i.DispatchEntries != nil {
			return nil
		}
		pc := uint16(i.Address)
		if options.HLEDispatch[pc] != "" || options.Decode.HLEDispatch[pc] != "" {
			return nil
		}
		for _, excluded := range options.ExcludeRanges {
			if pc >= excluded[0] && pc <= excluded[1] {
				return nil
			}
		}
		for _, barrier := range options.Decode.NativeReturnBarriers {
			if i.Address <= barrier[1] && i.Address+uint32(i.Length)-1 >= barrier[0] {
				return nil
			}
		}
	}
	return r
}

func returnWordStoreGuard(store ir.Write, m uint8) string {
	bank, address := "cpu->DB", fmt.Sprintf("0x%04xu", store.Seg.Offset)
	if store.Seg.Kind == ir.Direct {
		bank, address = "0x00u", fmt.Sprintf("(uint16)(cpu->D + 0x%02xu)", store.Seg.Offset)
	}
	return fmt.Sprintf("if (cpu->m_flag != %du || !cpu_return_word_store_disjoint(cpu, %s, %s, %du)) _return_origin = NULL;", m, bank, address, ir.AccumulatorWidth(m))
}
