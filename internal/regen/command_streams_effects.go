package regen

import (
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
)

// commandValue is relative to a handler's entry cursor. An operand is
// the value loaded from that cursor plus a known displacement, not a
// literal or the cursor itself.
type commandValue struct {
	kind  byte
	n     uint32
	width uint8
}

const (
	cmdPos byte = iota + 1
	cmdOperand
	cmdLiteral
	cmdMinusOne
	cmdBank
)

func (v commandValue) add(n uint32) commandValue {
	if v.kind == cmdPos && v.n+n <= 255 {
		v.n += n
		return v
	}
	return commandValue{}
}

type commandState struct {
	at              decoder.DecodeKey
	graph           *decoder.Graph
	a, x, y         commandValue
	stack           [8]commandValue
	depth           uint8
	clear, lostBank bool
	bankOffset      uint32
}

func (s *commandState) push(v commandValue, width uint8) bool {
	if int(s.depth) >= len(s.stack) {
		return false
	}
	v.width = width
	s.stack[s.depth] = v
	s.depth++
	return true
}
func (s *commandState) pop(width uint8) (commandValue, bool) {
	if s.depth == 0 {
		return commandValue{}, false
	}
	s.depth--
	v := s.stack[s.depth]
	s.stack[s.depth] = commandValue{}
	ok := v.width == width
	v.width = 0
	return v, ok
}

type commandOperand struct {
	offset, field uint32
	rtl           decoder.DecodeKey
	adjust        bool
	kind          string
}
type commandEffects struct {
	operand commandOperand
	step    uint32
	jump    uint32
	far     bool
	partial bool // one edge reached an unresolved call
}

// A handler can serve several command bytes and branch on the opcode
// when choosing an advance. Only narrow a branch when the original cursor
// and DB are still available and the full byte comparison is explicit.
func (c *commandStream) opcodeBranch(p pushedPath, op byte) (decoder.DecodeKey, bool) {
	var no decoder.DecodeKey
	a := commandOps(&p, 0xbd, 0x29, 0xc9) // LDA stream,X / AND #$ff / CMP #value
	if a == nil || a[0].Operand != uint32(c.base) || a[0].M != 0 || a[1].Operand != 255 {
		return no, false
	}
	j := p.peek()
	if j == nil || (j.Opcode != 0xf0 && j.Opcode != 0xd0) {
		return no, false
	}
	succ := p.g.Instructions[p.k].Successors
	if len(succ) != 2 {
		return no, false
	}
	taken := (a[2].Operand == uint32(op)) == (j.Opcode == 0xf0)
	for _, k := range succ {
		if taken == (k.PC != j.Address+uint32(j.Length)) {
			return k, true
		}
	}
	return no, false
}

// Match an explicit push of the script cursor and bank on a RAM stack
// with an inverse pop by a return command. Infer the fallthrough only
// from that return's adjustments, never from the pointer size alone.
func (c *commandStream) nestedAdvance(p pushedPath, jump uint32) uint32 {
	// Save X (the cursor) as a word and the current bank as a byte.
	save := commandOps(&p, 0xbb, 0xac, 0x8a, 0x99, 0xe2, 0xad, 0x99, 0xc2, 0xc8, 0xc8, 0xc8, 0x8c)
	if save == nil || save[3].M != 0 || save[5].M != 1 || save[5].Operand != c.slot || save[3].Operand+2 != save[6].Operand ||
		save[1].Operand != save[11].Operand || save[11].X != 0 {
		return 0
	}
	// The far jump itself was proven by indexedEffects. Match its nesting
	// counter as well to avoid borrowing a return from another protocol.
	call := commandOps(&p, 0xe2, 0xbd, 0x8d, 0xc2, 0xbd, 0xaa, 0xee)
	if call == nil || call[6].M != 0 {
		return 0
	}
	var step uint32
	for _, q := range c.handlers {
		pop := commandOps(&q, 0xbb, 0xac, 0x88, 0xe2, 0xb9, 0x8d, 0xc2, 0x88, 0x88, 0xbe, 0x8c)
		if pop == nil || pop[4].M != 1 || pop[5].Operand != c.slot || pop[9].X != 0 ||
			pop[1].Operand != save[1].Operand || pop[10].Operand != save[1].Operand ||
			pop[4].Operand != save[3].Operand || pop[9].Operand != save[3].Operand {
			continue
		}
		var n uint32
		for q.take(0xe8) != nil {
			n++
		}
		dec := q.take(0xce)
		j := q.peek()
		if dec == nil || dec.M != 0 || dec.Operand != call[6].Operand || j == nil || j.Opcode != 0x4c || j.Address&0xff0000|j.Operand != c.dispatch {
			continue
		}
		if n < jump+3 || n > 255 || step != 0 && n != step {
			return 0
		}
		step = n
	}
	return step
}

// Follow an indexed handler through register transfers, arithmetic, and
// stack spills. The walk only follows decoded edges and stops on unsupported
// operations. It may enter a single direct helper whose net effect on the
// cursor can be checked by following both sides of every branch.
func (c *commandStream) indexedEffects(op byte, p pushedPath, entries map[decoder.DecodeKey]*decoder.Graph, fields []decoder.RTLCallbackField) commandEffects {
	fx := c.walkCommand(op, commandState{at: p.k, graph: p.g, y: commandValue{kind: cmdPos}}, entries, fields)
	// Only follow a stacked callback's continuation when it has its own
	// decoded entry. Forget all live registers and DB across the callback.
	// A matched caller saved precisely one cursor below both return PCs.
	if fx.operand.kind == "stream-call" && fx.step == 0 && fx.jump == 0 {
		resume := fx.operand.rtl
		resume.PC++
		if g := entries[resume]; g != nil {
			s := commandState{at: resume, graph: g, lostBank: true}
			s.push(commandValue{kind: cmdPos}, 2)
			next := c.walkCommand(op, s, entries, fields)
			if next.operand.kind == "" && !next.far {
				fx.step, fx.jump, fx.partial = next.step, next.jump, next.partial
			}
		}
	}
	return fx
}

func (c *commandStream) walkCommand(op byte, start commandState, entries map[decoder.DecodeKey]*decoder.Graph, fields []decoder.RTLCallbackField) commandEffects {
	type visit struct {
		commandState
		caller     *decoder.Graph
		resume     decoder.DecodeKey
		savedDepth uint8
		ret        byte
	}
	var result commandEffects
	var zero commandValue
	work := []visit{{commandState: start}}
	seen := map[visit]bool{}
	for len(work) != 0 {
		s := work[len(work)-1]
		work = work[:len(work)-1]
		if seen[s] {
			continue
		}
		seen[s] = true
		if len(seen) > 512 || s.at.X != 0 {
			return commandEffects{}
		}
		path := pushedPath{c.repo, s.graph, s.at}
		i := path.peek()
		if i == nil || len(i.DispatchEntries) > 0 || i.NativeReturnTable != nil {
			return commandEffects{}
		}
		succ := s.graph.Instructions[s.at].Successors
		if i.Opcode == 0xbd && !s.lostBank && s.x.kind == cmdPos && s.x.n == 0 {
			if next, ok := c.opcodeBranch(path, op); ok {
				s.at = next
				s.a = commandValue{kind: cmdLiteral, n: uint32(op)}
				s.clear = false
				work = append(work, s)
				continue
			}
		}
		// A yielding handler may store its cursor and RTS instead of
		// dispatching immediately. Require that the same slot has a caller
		// storing X immediately before entering this interpreter.
		if s.caller == nil && i.Opcode == 0x8e && c.saved[i.Operand] && path.take(0x8e) != nil {
			// A handler may reset a separate variable before yielding.
			if j := path.peek(); j != nil && j.Opcode == 0xa9 {
				extra := commandOps(&path, 0xa9, 0x8d)
				if extra == nil {
					return commandEffects{}
				}
				if extra[1].Operand == c.slot || extra[1].Operand+1 == c.slot || extra[1].Operand+1 >= i.Operand && extra[1].Operand <= i.Operand+1 {
					return commandEffects{}
				}
			}
			if j := path.peek(); j != nil && j.Opcode == 0x60 {
				if s.depth != 0 || s.x.kind != cmdPos || s.x.n == 0 || s.bankOffset != 0 || result.step != 0 && result.step != s.x.n {
					return commandEffects{}
				}
				result.step = s.x.n
				continue
			}
		}
		if s.caller == nil && i.Opcode == 0x4c && i.Address&0xff0000|i.Operand == c.dispatch {
			if s.depth != 0 || s.x.n == 0 {
				return commandEffects{}
			}
			switch s.x.kind {
			case cmdPos:
				if s.bankOffset != 0 || result.step != 0 && result.step != s.x.n {
					return commandEffects{}
				}
				result.step = s.x.n
			case cmdOperand:
				far := s.bankOffset != 0
				if far && s.bankOffset != s.x.n+2 || result.jump != 0 && (result.jump != s.x.n || result.far != far) {
					return commandEffects{}
				}
				result.jump, result.far = s.x.n, far
			default:
				return commandEffects{}
			}
			continue
		}
		if i.Opcode == 0x60 || i.Opcode == 0x6b {
			if s.caller != nil {
				if s.depth != s.savedDepth || s.ret != i.Opcode || i.M != s.resume.M || i.X != s.resume.X {
					return commandEffects{}
				}
				s.graph, s.at = s.caller, s.resume
				s.caller = nil
				work = append(work, s)
			} else if i.Opcode == 0x6b {
				// A stacked far call takes a pointer from the script. The saved
				// cursor and local continuation must balance at the transfer.
				if s.depth != 5 {
					return commandEffects{}
				}
				stk := s.stack
				if stk[0].kind != cmdPos || stk[0].n != 0 || stk[0].width != 2 || stk[1].kind != cmdLiteral || stk[1].width != 1 ||
					stk[2].kind != cmdLiteral || stk[2].width != 2 || stk[1].n<<16|stk[2].n != i.Address ||
					stk[3].kind != cmdOperand || stk[3].width != 1 || stk[4].width != 2 || stk[3].n != stk[4].n+2 ||
					stk[4].kind != cmdOperand && stk[4].kind != cmdMinusOne {
					return commandEffects{}
				}
				res := commandOperand{offset: stk[4].n, rtl: s.at, adjust: stk[4].kind == cmdOperand, kind: "stream-call"}
				if result.operand.offset != 0 && result.operand != res {
					return commandEffects{}
				}
				result.operand = res
			}
			continue
		}
		if len(succ) == 0 {
			return commandEffects{}
		}
		if i.Mode == cpu65816.ABS && (i.Operand == c.slot || i.M == 0 && i.Operand+1 == c.slot) {
			switch i.Mnemonic {
			case "ASL", "LSR", "ROL", "ROR", "INC", "DEC":
				return commandEffects{}
			case "STA", "STZ", "STX", "STY":
				if i.Operand != c.slot {
					return commandEffects{}
				}
			}
		}
		clear := s.clear
		s.clear = false
		switch i.Mnemonic {
		case "TYX":
			s.x = s.y
		case "TXY":
			s.y = s.x
		case "TAX":
			s.x = s.a
			if i.M != 0 {
				s.x = zero
			}
		case "TAY":
			s.y = s.a
			if i.M != 0 {
				s.y = zero
			}
		case "TYA":
			s.a = s.y
			if i.M != 0 {
				s.a = zero
			}
		case "TXA":
			s.a = s.x
			if i.M != 0 {
				s.a = zero
			}
		case "INX":
			s.x = s.x.add(1)
		case "INY":
			s.y = s.y.add(1)
		case "DEX":
			s.x = zero
		case "DEY":
			s.y = zero
		case "LDA", "LDX", "LDY":
			v := zero
			if i.Opcode == 0xad && i.M == 1 && i.Operand == c.slot {
				v = commandValue{kind: cmdBank}
			} else if i.Mode == cpu65816.IMM {
				v = commandValue{kind: cmdLiteral, n: i.Operand}
			} else if i.Mode == cpu65816.ABSX || i.Mode == cpu65816.ABSY {
				idx := s.x
				if i.Mode == cpu65816.ABSY {
					idx = s.y
				}
				off := i.Operand + idx.n - uint32(c.base)
				if !s.lostBank && idx.kind == cmdPos && off > 0 && off <= 255 {
					v = commandValue{kind: cmdOperand, n: off}
					// Two overlapping 16-bit loads copy all three pointer bytes.
					if s.caller == nil && i.M == 0 && i.Opcode == 0xbd {
						a := commandOps(&path, 0xbd, 0x99, 0xbd, 0x99)
						if a != nil && a[0].Operand+1 == a[2].Operand && a[1].Operand+1 == a[3].Operand {
							for _, f := range fields {
								if !f.Long && a[1].Operand == f.Base {
									res := commandOperand{offset: off, field: f.Base, kind: "stream-field"}
									if result.operand.offset != 0 && result.operand != res {
										return commandEffects{}
									}
									result.operand = res
									break
								}
							}
						}
					}
				}
			}
			switch i.Mnemonic {
			case "LDA":
				s.a = v
			case "LDX":
				s.x = v
			case "LDY":
				s.y = v
			}
		case "CLC":
			s.clear = true
		case "ADC":
			if i.M == 0 && clear && i.Mode == cpu65816.IMM {
				s.a = s.a.add(i.Operand)
			} else {
				s.a = zero
			}
		case "DEC":
			if i.Mode == cpu65816.ACC {
				if i.M == 0 && s.a.kind == cmdOperand {
					s.a.kind = cmdMinusOne
				} else {
					s.a = zero
				}
			}
		case "AND", "ORA", "EOR", "SBC", "ASL", "LSR", "ROL", "ROR", "INC":
			s.a = zero
		case "PHX":
			if !s.push(s.x, 2) {
				return commandEffects{}
			}
		case "PHY":
			if !s.push(s.y, 2) {
				return commandEffects{}
			}
		case "PHA":
			if !s.push(s.a, 2-i.M) {
				return commandEffects{}
			}
		case "PLX", "PLY", "PLA", "PLB":
			width := uint8(2)
			if i.Mnemonic == "PLB" {
				width = 1
			} else if i.Mnemonic == "PLA" {
				width = 2 - i.M
			}
			v, ok := s.pop(width)
			if !ok || s.caller != nil && s.depth < s.savedDepth {
				return commandEffects{}
			}
			switch i.Mnemonic {
			case "PLB":
				s.lostBank = v.kind != cmdBank
			case "PLX":
				s.x = v
			case "PLY":
				s.y = v
			case "PLA":
				s.a = v
			}
		case "JSL", "JSR":
			if s.caller != nil || len(succ) != 1 || !path.enter(entries) || path.g == s.graph {
				// Stop this path at the call. A separate path that actually reaches
				// the dispatcher still supplies an open edge. Never assume that an
				// unknown callee returns, balances the stack or preserves registers.
				result.partial = true
				continue
			}
			s.savedDepth = s.depth
			s.ret = 0x60
			if i.Opcode == 0x22 {
				s.ret = 0x6b
			}
			s.caller, s.resume = s.graph, succ[0]
			s.graph, s.at = path.g, path.k
			work = append(work, s)
			continue
		case "STA", "STZ", "STX", "STY":
			if i.Mode == cpu65816.ABS && i.Operand == c.slot {
				if i.Opcode != 0x8d || i.M != 1 || s.a.kind != cmdOperand {
					return commandEffects{}
				}
				s.bankOffset = s.a.n
			}
		case "REP", "SEP":
			if i.Operand&0x20 != 0 {
				s.a = zero
			}
		case "CMP", "CPX", "CPY", "BIT", "NOP", "JMP", "BRA", "BRL", "BNE", "BEQ", "BPL", "BMI", "BCS", "BCC", "BVS", "BVC", "SEC":
		default:
			return commandEffects{}
		}
		for _, k := range succ {
			s.at = k
			work = append(work, s)
		}
	}
	if result.partial {
		// Retain only a fixed cursor edge, not operands or bank changes
		// observed on a path with an unverified exit.
		return commandEffects{step: result.step, partial: true}
	}
	return result
}
