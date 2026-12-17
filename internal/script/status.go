package script

import (
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
)

// SetNZ and register transfers refresh both the live mirrors and the
// separate cached P bits. A later compare updates only the mirrors.
// Prove overwrite of the cache on every following path before eliminating
// the pack, keeping both mirrors for branches and arithmetic.
func (b *block) deadCachedNZ() map[uint16]bool {
	writes := map[uint16]bool{}
	kills := map[uint16]bool{}
	for pc, st := range b.ops {
		i := st.i
		if st.next != pc+uint16(i.Length) || !validInstruction(i, 0, 0) {
			continue
		}
		n := 0
		for _, op := range lowering.Lower(i, func() ir.Value { n++; return ir.Value{ID: n} }) {
			switch op.(type) {
			case ir.SetNZ, ir.Transfer:
				writes[pc] = true
				kills[pc] = true
			}
		}
	}
	// Start with no facts on backedges. Unresolved exits, folded
	// transactions, calls and instruction boundaries stay conservative.
	for changed := true; changed; {
		changed = false
		for pc, st := range b.ops {
			if kills[pc] {
				continue
			}
			i := st.i
			if st.next != pc+uint16(i.Length) {
				continue
			}
			next := st.next
			switch i.Opcode {
			case 0x60, 0x7c, 0xfc, 0x20, 0xe2:
				continue
			case 0x4c, 0x80, 0x82:
				next = uint16(i.Operand)
			default:
				if conditional[i.Mnemonic] != "" && !kills[uint16(i.Operand)] {
					continue
				}
			}
			if kills[next] {
				kills[pc] = true
				changed = true
			}
		}
	}
	for pc := range writes {
		if !kills[b.ops[pc].next] {
			delete(writes, pc)
		}
	}
	return writes
}

// Rewrite scalar operations only. An existing device transaction or
// another specialized memory implementation must keep its own contract.
func (b *block) trimStatus(dead map[uint16]bool) {
	for pc := range dead {
		st := b.ops[pc]
		original, ok := Operation(st.i)
		if !ok || original != st.code {
			continue
		}
		code, ok := emitOperation(st.i, nil, false)
		if !ok {
			continue
		}
		st.code = code
		b.ops[pc] = st
	}
}
