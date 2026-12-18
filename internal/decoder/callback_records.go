package decoder

// RTLCallbackField identifies an indexed word and bank at +2 consumed by
// a decoded RTL. Short fields are direct-page offsets. Long fields retain
// their full bus address. Neither proves D or DB at a separate writer.
type RTLCallbackField struct {
	Base uint32
	Long bool
	RTL  DecodeKey
}

// RTLCallbackFields reuses the scratch-and-resume reader from auto_rtl_fields.
// Also accept a tail call that pushes a field directly and has no scratch.
// In both cases the decode key at RTL supplies the sole observed entry width.
func RTLCallbackFields(g *Graph, options Options) []RTLCallbackField {
	var fields []RTLCallbackField
	for _, key := range g.Order {
		if key.M != 1 || key.X != 0 {
			continue
		}
		op := g.Instructions[key].Instruction.Opcode
		if op != 0xb5 && op != 0xbf { // LDA dp,X or LDA long,X
			continue
		}
		if op == 0xb5 {
			facts := rtlFieldDispatch(g, key, options)
			if len(facts) != 0 {
				primary := facts[0]
				fields = append(fields, RTLCallbackField{Base: primary.field, RTL: primary.site})
				for _, f := range facts[1:] {
					if f.kind == rtlLongField {
						fields = append(fields, RTLCallbackField{Base: f.slot, Long: true, RTL: primary.site})
					}
				}
				continue
			}
		}
		// LDA bank,X / PHA / REP / LDA word,X / DEC / PHA / [SEP] / RTL.
		var a [8]uint32
		rtl, ok := rtlSequence(g, key, options, []byte{op, 0x48, 0xc2, op, 0x3a, 0x48, 0x6b}, a[:])
		if !ok {
			rtl, ok = rtlSequence(g, key, options, []byte{op, 0x48, 0xc2, op, 0x3a, 0x48, 0xe2, 0x6b}, a[:])
			if !ok || a[6] != 0x20 {
				continue
			}
		}
		if a[2] == 0x20 && a[0] == a[3]+2 && uint16(a[3]) <= 0xfffd {
			fields = append(fields, RTLCallbackField{Base: a[3], Long: op == 0xbf, RTL: rtl})
		}
	}
	return fields
}

// RTLSelectorRange describes a candidate stride-six prefix. The dispatcher
// multiplies a byte by three. Only expand when callers independently supply
// neighboring even selectors and no literal caller contradicts this spacing.
// Do not extrapolate past the last witnessed selector or across 8-bit wrap.
type RTLSelectorRange struct {
	Base uint32
	Last uint8
	RTL  DecodeKey
}

func RTLSelectorRanges(facts []RTLSelectorFact) []RTLSelectorRange {
	calls := make(map[uint32]map[byte]bool)
	for _, f := range facts {
		if f.call {
			if calls[f.entry] == nil {
				calls[f.entry] = map[byte]bool{}
			}
			calls[f.entry][f.selector] = true
		}
	}
	var ranges []RTLSelectorRange
	for _, f := range facts {
		if f.call {
			continue
		}
		valid, adjacent, last := true, false, byte(0)
		for n := range calls[f.entry] {
			if n&1 != 0 || int(n)*3 > 255 {
				valid = false
				break
			}
			if n > 2 && calls[f.entry][n-2] {
				adjacent = true
			}
			last = max(last, n)
		}
		if valid && adjacent {
			ranges = append(ranges, RTLSelectorRange{Base: f.table, Last: last, RTL: f.site})
		}
	}
	return ranges
}

// CallbackCopy records one pointer copy into an indexed field. A zero
// stride denotes a fixed staging slot, not a ROM table.
type CallbackCopy struct {
	Field         uint32
	Store         byte
	Source        uint32
	Stride, Count uint32
}

// RTLCallbackCopies matches contiguous decoded transfers only. Tracking a
// ROM source requires the low-bit selector mask as well as the exact scale.
func RTLCallbackCopies(g *Graph, options Options) []CallbackCopy {
	var copies []CallbackCopy
	for _, key := range g.Order {
		if key.M != 0 || key.X != 0 {
			continue
		}
		switch g.Instructions[key].Instruction.Opcode {
		case 0xad: // LDA abs / STA field / LDA abs+1 or +2 / STA field+1 or +2
			for _, store := range []byte{0x95, 0x99, 0x9d, 0x9f} {
				var a [5]uint32
				if _, ok := rtlSequence(g, key, options, []byte{0xad, store, 0xad, store}, a[:]); ok && a[2] == a[0]+1 && a[3] == a[1]+1 && a[0] <= 0xfffd {
					copies = append(copies, CallbackCopy{Field: a[1], Store: store, Source: a[0]})
				}
				if _, ok := rtlSequence(g, key, options, []byte{0xad, store, 0xe2, 0xad, store}, a[:]); ok && a[2] == 0x20 && a[3] == a[0]+2 && a[4] == a[1]+2 {
					copies = append(copies, CallbackCopy{Field: a[1], Store: store, Source: a[0]})
				}
			}
		case 0x29: // Mask index, scale, TAX, then copy X-indexed ROM to Y-indexed destination.
			mask := g.Instructions[key].Instruction.Operand
			if mask == 0 || mask > 0xff || mask&(mask+1) != 0 {
				continue
			}
			// ASL twice, or (2*A + saved A) * 2 with a cleared carry.
			for _, scale := range [][]byte{{0x0a, 0x0a}, {0x8d, 0x0a, 0x18, 0x6d, 0x0a}, {0x85, 0x0a, 0x18, 0x65, 0x0a}} {
				ops := append([]byte{0x29}, scale...)
				ops = append(ops, 0xaa, 0xbf, 0x99, 0xe2, 0xbf, 0x99)
				var a [12]uint32
				if _, ok := rtlSequence(g, key, options, ops, a[:]); !ok {
					continue
				}
				stride := uint32(4)
				if len(scale) == 5 {
					if a[1] != a[4] {
						continue
					}
					stride = 6
				}
				copyArgs := a[len(scale)+2:]
				if copyArgs[2] == 0x20 && copyArgs[3] == copyArgs[0]+2 && copyArgs[4] == copyArgs[1]+2 {
					copies = append(copies, CallbackCopy{Field: copyArgs[1], Store: 0x99, Source: copyArgs[0], Stride: stride, Count: mask + 1})
				}
			}
		}
	}
	return copies
}

// CallbackLiteral carries a paired word / bank write. The store mode is
// part of the key so an X store cannot consume a Y bank or vice versa.
type CallbackLiteral struct {
	Field, Target, Source uint32
	Store                 byte
}

// RTLCallbackLiterals follows short straight-line initializers. Banks may
// precede the words, and writes to disjoint fields can be interleaved.
// No call, branch, write to an index, or unknown store may intervene.
func RTLCallbackLiterals(g *Graph, options Options) []CallbackLiteral {
	var pairs []CallbackLiteral
	for _, head := range g.Order {
		if head.X != 0 {
			continue
		}
		switch g.Instructions[head].Instruction.Opcode {
		case 0xa9, 0xa2, 0xa0:
		default:
			continue
		}
		k := head
		var field, target, source uint32
		var mode byte
		var haveWord bool
		for n := 0; n < 12; n++ {
			d := g.Instructions[k]
			if d == nil || len(d.Successors) != 1 || d.Successors[0].PC != k.PC+uint32(d.Instruction.Length) {
				break
			}
			op := d.Instruction.Opcode
			if n > 0 && (op == 0xc2 || op == 0xe2) && d.Instruction.Operand == 0x20 {
				k = d.Successors[0]
				continue
			}
			s := g.Instructions[d.Successors[0]]
			if s == nil {
				break
			}
			store, word := s.Instruction.Opcode, k.M == 0
			switch {
			case op == 0xa9 && (store == 0x95 || store == 0x99 || store == 0x9d || store == 0x9f || store == 0x8d):
			case n == 0 && (op == 0xa2 && store == 0x8e || op == 0xa0 && store == 0x8c):
				store, word = 0x8d, true // 16-bit STX/STY staging write
			default:
				goto done
			}
			addr, value := s.Instruction.Operand, d.Instruction.Operand
			if !word && uint16(addr) < 2 {
				break
			}
			base := addr
			if !word {
				base -= 2
				value <<= 16
			}
			if uint16(base) > 0xfffd || store == 0x95 && base > 0xfd {
				break
			}
			if n == 0 {
				field, mode, haveWord, target, source = base, store, word, value, s.Key.PC
			} else if mode != store {
				break
			} else if field == base && word != haveWord {
				end := s.Key.PC + uint32(s.Instruction.Length) - 1
				if word {
					source = s.Key.PC
				}
				if head.PC>>16 == end>>16 && !nativeReturnBlocked(head.PC, end, options) && uint16(target|value) != 0 {
					pairs = append(pairs, CallbackLiteral{Field: field, Store: mode, Target: target | value, Source: source})
				}
				break
			} else if addr < field+3 && (addr >= field || word && addr+1 == field) {
				break
			}
			if len(s.Successors) != 1 || s.Successors[0].PC != s.Key.PC+uint32(s.Instruction.Length) {
				break
			}
			k = s.Successors[0]
		}
	done:
	}
	return pairs
}
