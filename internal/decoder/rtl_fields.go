package decoder

// RTLFieldFact represents one piece of an open three-byte pointer flow.
// Static matching of field offsets cannot prove that D, DB, X or the memory
// contents agree between graphs. It can only identify additional decode roots.
type RTLFieldFact struct {
	kind        byte
	slot, field uint32
	address     uint32
	site        DecodeKey
}

const (
	rtlStage byte = iota
	rtlCopy
	rtlUpdate
	rtlDispatch
	rtlLongField
	rtlLongUpdate
	rtlPairedField
	rtlPairedUpdate
)

// RTLFieldFacts follows decoded paths only. Each fact is local so callers can
// release a function's graph before joining the inventory across banks.
func RTLFieldFacts(g *Graph, options Options, fieldBank bool) []RTLFieldFact {
	var facts []RTLFieldFact
	for _, key := range g.Order {
		if key.X != 0 {
			continue // only the 16-bit indexed protocol is recognized
		}
		op := g.Instructions[key].Instruction.Opcode
		var fact RTLFieldFact
		switch op {
		case 0xa2, 0xa0: // LDX/Y #word, STX/Y slot, LDA #bank, STA slot+2
			if key.M != 1 {
				continue
			}
			store := byte(0x8e) // STX
			if op == 0xa0 {
				store = 0x8c // STY
			}
			var a [4]uint32
			if _, ok := rtlSequence(g, key, options, []byte{op, store, 0xa9, 0x8d}, a[:]); !ok ||
				a[1]+2 != a[3] {
				continue
			}
			fact = RTLFieldFact{kind: rtlStage, slot: a[1], address: a[2]<<16 | a[0]}
		case 0xad: // Copy a triple with overlapping 16-bit loads/stores.
			if key.M != 0 {
				continue
			}
			var a [4]uint32
			if _, ok := rtlSequence(g, key, options, []byte{0xad, 0x95, 0xad, 0x95}, a[:]); !ok ||
				a[2] != a[0]+1 || a[3] != a[1]+1 || a[0] > 0xfffd || a[1] > 0xfd {
				continue
			}
			fact = RTLFieldFact{kind: rtlCopy, slot: a[0], field: a[1]}
		case 0xa9: // A follow-up callback written directly to the indexed field.
			if key.M != 0 {
				continue
			}
			edges := g.Instructions[key].Successors
			if len(edges) != 1 || g.Instructions[edges[0]] == nil {
				continue
			}
			store := g.Instructions[edges[0]].Instruction.Opcode
			kind := rtlUpdate
			switch store {
			case 0x95: // STA dp,X
			case 0x99, 0x9d:
				// Absolute offsets alone do not establish a common D/DB.
				// Only infer these weaker matches in opted-in banks.
				if !fieldBank {
					continue
				}
			case 0x9f:
				kind = rtlLongUpdate
			default:
				continue
			}
			var a [5]uint32
			if _, ok := rtlSequence(g, key, options, []byte{0xa9, store, 0xe2, 0xa9, store}, a[:]); !ok ||
				a[2] != 0x20 || a[4] != a[1]+2 || uint16(a[1]) > 0xfffd {
				continue
			}
			fact = RTLFieldFact{kind: kind, field: a[1], address: a[3]<<16 | a[0]}
			if fieldBank && store == 0x95 {
				facts = append(facts, rtlPairedUpdates(g, key, options)...)
			}
		case 0xb5:
			if !fieldBank || key.M != 1 {
				continue
			}
			facts = append(facts, rtlFieldDispatch(g, key, options)...)
			continue
		default:
			continue
		}
		facts = append(facts, fact)
	}
	return facts
}

// Some initializers store a primary dp,X callback and two adjacent
// absolute,X callbacks. The latter share a width switch, with both banks
// followed by both addresses. Require the same X register throughout.
// DB is unknown, so these hints need a matching pair of long readers.
func rtlPairedUpdates(g *Graph, key DecodeKey, options Options) []RTLFieldFact {
	ops := [...]byte{
		0xa9, 0x95, 0xe2, 0xa9, 0x95, // primary field already matched
		0xa9, 0x9d, 0xa9, 0x9d, 0xc2, // both bank bytes and REP
		0xa9, 0x9d, 0xa9, 0x9d, 0xe2, // both address words and SEP
	}
	var a [len(ops)]uint32
	last, ok := rtlSequence(g, key, options, ops[:], a[:])
	if !ok || last.M != 0 || last.X != 0 || a[9] != 0x20 || a[14] != 0x20 ||
		a[6] != a[11]+2 || a[8] != a[13]+2 || (a[11]+3 != a[13] && a[13]+3 != a[11]) {
		return nil
	}
	base := min(a[11], a[13])
	return []RTLFieldFact{
		{kind: rtlPairedUpdate, field: a[1], slot: base, address: a[5]<<16 | a[10]},
		{kind: rtlPairedUpdate, field: a[1], slot: base, address: a[7]<<16 | a[12]},
	}
}

func rtlFieldDispatch(g *Graph, key DecodeKey, options Options) []RTLFieldFact {
	ops := [...]byte{
		0xb5, 0x8d, 0xc2, 0xb5, 0xf0, 0x8d, // LDA bank,X / STA scratch+2 / REP / LDA field,X / BEQ null / STA scratch
		0xe2, 0xa9, 0x48, 0xc2, 0xa9, 0x48, // push return bank and return PC-1
		0xe2, 0xad, 0x48, 0xc2, 0x9c, 0xad, // push handler bank, clear independent word, reload pointer
		0x3a, 0x48, 0xe2, 0x6b, // DEC / PHA / SEP / RTL
	}
	var a [len(ops)]uint32
	rtl, ok := rtlSequence(g, key, options, ops[:], a[:])
	if !ok || rtl.M != 1 || rtl.X != 0 || uint16(rtl.PC) == 0xffff ||
		a[2] != 0x20 || a[6] != 0x20 || a[9] != 0x20 || a[12] != 0x20 || a[15] != 0x20 || a[20] != 0x20 {
		return nil
	}
	field, scratch, clear := a[3], a[5], a[16]
	if a[0] != field+2 || a[1] != scratch+2 || a[13] != a[1] || a[17] != scratch ||
		clear == 0xffff || (clear < scratch+3 && scratch < clear+2) ||
		a[7] != rtl.PC>>16 || a[10] != uint32(uint16(rtl.PC)) || uint16(a[4]) <= uint16(rtl.PC) {
		return nil
	}
	facts := []RTLFieldFact{{kind: rtlDispatch, field: field, address: rtl.PC + 1, site: rtl}}
	// An alternate long-indexed pair may set the bank scratch, then branch
	// with a nonzero address in A to the exact STA scratch in this graph.
	// Require the same decoded status history and the same synthetic RTL.
	long := map[uint32]bool{}
	join, _ := rtlSequence(g, key, options, ops[:6], a[:6])
	for _, head := range g.Order {
		if head.M != 1 || head.X != 0 || g.Instructions[head].Instruction.Opcode != 0xbf {
			continue
		}
		var load [5]uint32
		branch, ok := rtlSequence(g, head, options, []byte{0xbf, 0x8d, 0xc2, 0xbf, 0xd0}, load[:])
		if !ok || load[0] != load[3]+2 || uint16(load[3]) > 0xfffd || load[1] != scratch+2 || load[2] != 0x20 {
			continue
		}
		edges := g.Instructions[branch].Successors
		if len(edges) != 2 || edges[1] != join || uint16(load[4]) != uint16(join.PC) {
			continue
		}
		facts = append(facts, RTLFieldFact{kind: rtlLongField, field: field, slot: load[3]})
		long[load[3]] = true
	}
	// Only readers that join this exact dispatcher can establish a pair.
	// Keep full bank addresses until proving adjacency without wrap.
	for base := range long {
		if uint16(base) <= 0xfffa && long[base+3] {
			facts = append(facts, RTLFieldFact{kind: rtlPairedField, field: field, slot: base & 0xffff})
		}
	}
	return facts
}

// RTLFieldTargets joins staged literals, copies and consumers. An unrelated
// indexed address constant alone never seeds discovery. Keep the actual RTL
// and register every return width because the callee can change P.
func RTLFieldTargets(facts []RTLFieldFact) []Variant {
	staged := map[uint32]map[uint32]bool{}
	active := map[uint32]bool{}
	for _, f := range facts {
		switch f.kind {
		case rtlStage:
			if staged[f.slot] == nil {
				staged[f.slot] = map[uint32]bool{}
			}
			staged[f.slot][f.address] = true
		case rtlDispatch:
			active[f.field] = true
		}
	}
	handlers, resumes, linked := map[uint32]bool{}, map[uint32]bool{}, map[uint32]bool{}
	for _, f := range facts {
		if f.kind == rtlCopy && active[f.field] && len(staged[f.slot]) != 0 {
			linked[f.field] = true
			for addr := range staged[f.slot] {
				handlers[addr] = true
			}
		}
	}
	longFields := map[uint32]bool{}
	pairedFields := map[[2]uint32]bool{}
	for _, f := range facts {
		if linked[f.field] {
			switch f.kind {
			case rtlUpdate:
				handlers[f.address] = true
			case rtlDispatch:
				resumes[f.address] = true
			case rtlLongField:
				longFields[f.slot] = true
			case rtlPairedField:
				pairedFields[[2]uint32{f.field, f.slot}] = true
			}
		}
	}
	for _, f := range facts {
		if f.kind == rtlLongUpdate && longFields[f.field] ||
			f.kind == rtlPairedUpdate && pairedFields[[2]uint32{f.field, f.slot}] {
			handlers[f.address] = true
		}
	}
	var roots []Variant
	for _, address := range sortedAddresses(handlers) {
		if uint16(address) != 0 { // BEQ treats a zero low word as null
			roots = append(roots, Variant{Address: address, M: 1, X: 0})
		}
	}
	for _, address := range sortedAddresses(resumes) {
		for m := uint8(0); m < 2; m++ {
			for x := uint8(0); x < 2; x++ {
				roots = append(roots, Variant{Address: address, M: m, X: x})
			}
		}
	}
	return roots
}
