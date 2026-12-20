package decoder

import "github.com/DerrickGold/snesrecomp-go/internal/cpu65816"

// A selector calls a guard from a ROM record, advances X by a fixed stride,
// and publishes a word from the selected record when the guard ends the loop.
type recordSelector struct {
	guard, stride, field uint16
	loopCarry            uint8
}

func selectorStore(graph *Graph, key DecodeKey, input *indexNode) (scriptStore, bool) {
	call := graph.Instructions[key].Instruction
	if key.M != 0 || key.X != 0 || call.Opcode != 0xfc {
		return scriptStore{}, false
	}
	at := key
	next := func(length uint8) *cpu65816.Instruction {
		at.PC = at.PC&0xff0000 | uint32(uint16(at.PC)+uint16(length))
		if d := graph.Instructions[at]; d != nil {
			return d.Instruction
		}
		return nil
	}
	branch := next(call.Length)
	var stride uint16
	for branch != nil && branch.Mnemonic == "INX" && stride < 32 {
		stride++
		branch = next(branch.Length)
	}
	if stride == 0 || branch == nil || (branch.Mnemonic != "BCC" && branch.Mnemonic != "BCS") ||
		uint16(branch.Operand) != uint16(key.PC) {
		return scriptStore{}, false
	}
	load := next(branch.Length)
	if load == nil || load.Mnemonic != "LDA" || load.Mode != cpu65816.ABSX {
		return scriptStore{}, false
	}
	store := next(load.Length)
	if store == nil || store.Mnemonic != "STA" || store.Mode != cpu65816.ABS ||
		store.Operand < 0x100 || store.Operand >= 0x1fff {
		return scriptStore{}, false
	}
	loopCarry := uint8(1) // bit 0 describes C=0, bit 1 describes C=1
	if branch.Mnemonic == "BCS" {
		loopCarry = 2
	}
	return scriptStore{
		slot: uint16(store.Operand), value: input,
		selector: &recordSelector{guard: uint16(call.Operand), stride: stride, field: uint16(load.Operand), loopCarry: loopCarry},
	}, true
}

// selectorGuard keeps just the carry contract of small, same-width predicates
// that leave X, DB and the stack untouched. A stack-consuming return or another
// opaque guard ends the walk without reading later records.
func (w *scriptWalker) selectorGuard(pc uint32) [2]uint8 {
	if w.guards == nil {
		w.guards = map[uint32][2]uint8{}
	}
	if result, ok := w.guards[pc]; ok {
		return result
	}
	result := w.decodeSelectorGuard(pc)
	w.guards[pc] = result
	return result
}

func (w *scriptWalker) decodeSelectorGuard(pc uint32) [2]uint8 {
	g, err := DecodeFunction(w.image, byte(pc>>16), uint16(pc), 0, 0,
		Options{MaxInstructions: 64, DataRegions: w.regions})
	if err != nil || len(g.Instructions) == 0 {
		return [2]uint8{}
	}
	for _, d := range g.Instructions {
		if d.Instruction == nil || d.Key.M != 0 || d.Key.X != 0 {
			return [2]uint8{}
		}
		switch d.Instruction.Mnemonic {
		case "LDA", "LDY", "AND", "ORA", "EOR", "BIT", "INC", "DEC",
			"BEQ", "BNE", "BMI", "BPL", "BVC", "BVS", "BRA", "NOP", "SEC", "CLC", "RTS":
		default:
			return [2]uint8{}
		}
		if d.Instruction.Mnemonic != "RTS" && len(d.Successors) == 0 {
			return [2]uint8{}
		}
		for _, next := range d.Successors {
			if g.Instructions[next] == nil {
				return [2]uint8{}
			}
		}
	}
	var result [2]uint8
	for input := range result {
		// Revisit a block only when a different carry reaches it.
		type state struct {
			key   DecodeKey
			carry uint8
		}
		queue := []state{{g.Entry, 1 << input}}
		seen := map[state]bool{}
		for n := 0; n < len(queue); n++ {
			s := queue[n]
			if seen[s] {
				continue
			}
			seen[s] = true
			d := g.Instructions[s.key]
			switch d.Instruction.Mnemonic {
			case "CLC":
				s.carry = 1
			case "SEC":
				s.carry = 2
			case "RTS":
				result[input] |= s.carry
			}
			for _, next := range d.Successors {
				queue = append(queue, state{next, s.carry})
			}
		}
	}
	return result
}

func (w *scriptWalker) storeValue(store scriptStore, bank byte, registers map[string][]uint16, env *walkEnv) scriptValue {
	value := w.eval(store.value, bank, registers, env)
	sel := store.selector
	if sel == nil {
		return value
	}
	var selected []uint16
	for _, start := range value.values {
		carry := uint8(3)
		record := uint32(start)
		for trip := 0; trip < scriptWalkListLimit; trip++ {
			guard, ok := w.word(bank, record+uint32(sel.guard))
			if !ok || !w.code(bank, guard) {
				break
			}
			result := w.selectorGuard(Address24(bank, guard))
			var returned uint8
			for i, mask := range result {
				if carry&(1<<i) != 0 {
					returned |= mask
				}
			}
			record += uint32(sel.stride)
			if returned&(3^sel.loopCarry) != 0 {
				if pointer, ok := w.word(bank, record+uint32(sel.field)); ok && pointer >= 0x8000 {
					selected = append(selected, pointer)
				}
			}
			if returned&sel.loopCarry == 0 {
				break
			}
			carry = sel.loopCarry
		}
	}
	return scriptValue{values: capValues(selected), known: len(selected) != 0}
}

// A callback can be a short entry shim to an already decoded routine. The
// strict heuristic probe can reject that shim after descending into the
// routine's own open dispatches. A callback field from a selected descriptor
// supplies stronger evidence for the shim itself.
func (w *scriptWalker) recordCallbackTail(pc uint32, m, x uint8, entries map[threadedProbe]bool) bool {
	bank, address := byte(pc>>16), uint16(pc)
	for step := 0; step < 16 && w.code(bank, address); step++ {
		offset, err := w.image.Offset(bank, address)
		if err != nil {
			return false
		}
		i, err := cpu65816.DecodeMapped(w.image, nil, offset, address, bank, m, x)
		if err != nil || i == nil {
			return false
		}
		if i.Opcode == 0x4c {
			return entries[threadedProbe{Address24(bank, uint16(i.Operand)), m, x}]
		}
		if transfersControl(i) || i.Mnemonic == "WDM" || i.Mnemonic == "PLP" || i.Mnemonic == "XCE" {
			return false
		}
		state := PostState(i, DecodeKey{M: m, X: x})
		m, x = state.M, state.X
		address += uint16(i.Length)
	}
	return false
}
