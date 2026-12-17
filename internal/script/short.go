package script

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
)

// Only a pure, wide memory-to-register copy followed by a matching NZ
// update can be speculated. A write or any other side effect is a barrier.
func shortLoad(i *instruction, reg ir.Reg) (ir.SegRef, bool) {
	if i == nil {
		return ir.SegRef{}, false
	}
	id := 0
	ops := lowering.Lower(i, func() ir.Value { id++; return ir.Value{ID: id} })
	if len(ops) != 3 {
		return ir.SegRef{}, false
	}
	r, ok := ops[0].(ir.Read)
	if !ok || r.Width != 2 || ops[1] != (ir.WriteReg{Reg: reg, Src: r.Out}) ||
		ops[2] != (ir.SetNZ{Src: r.Out, Width: 2}) {
		return ir.SegRef{}, false
	}
	return r.Seg, true
}

// An otherwise opaque handler can still have a self-contained short exit.
// Match two dependent loads and a zero test ending in RTS, or a balanced
// cursor save/restore and indexed tail. A miss resumes the original public
// entry before any local or guest state has changed.
func (p *planner) shortExit(pc uint16) (*block, bool) {
	if p.Program == nil || p.Bank&0x40 != 0 {
		return nil, false
	}
	if _, ok := p.Entries[pc]; !ok {
		return nil, false
	}
	// Require an ordinary surviving wide decode. This rejects overrides,
	// collapsed dispatches, constant-branch rewrites and conflicting widths.
	instructionAt := func(at uint16) *instruction {
		i := p.Nodes[at]
		if at < 0x8000 || i == nil || !p.permitted(at) || !reflect.DeepEqual(i, p.decode(at, 0)) {
			return nil
		}
		return i
	}
	first := instructionAt(pc)
	if first == nil {
		return nil, false
	}
	pushed := first.Mnemonic == "PHX"
	if pushed {
		first = instructionAt(pc + 1)
	}
	if first == nil || first.Mnemonic != "LDX" && first.Mnemonic != "LDY" {
		return nil, false
	}
	index, reg := ir.X, "x"
	if first.Mnemonic == "LDY" {
		index, reg = ir.Y, "y"
	}
	slot, ok := shortLoad(first, index)
	if !ok || slot.Kind != ir.Direct || slot.Index != nil || slot.Offset > 0xff {
		return nil, false
	}
	second := instructionAt(uint16(first.Address) + uint16(first.Length))
	field, ok := shortLoad(second, ir.A)
	if !ok || field.Index == nil || *field.Index != index || field.Offset > 0x1ffe ||
		field.Kind != ir.Direct && field.Kind != ir.AbsoluteBank {
		return nil, false
	}
	branch := instructionAt(uint16(second.Address) + uint16(second.Length))
	if branch == nil || branch.Mnemonic != "BEQ" && branch.Mnemonic != "BNE" {
		return nil, false
	}
	at := uint16(branch.Operand)
	if pushed {
		for _, op := range []string{"PLX", "INX", "INX"} {
			i := instructionAt(at)
			if i == nil || i.Mnemonic != op {
				return nil, false
			}
			at += uint16(i.Length)
		}
	}
	term := instructionAt(at)
	if term == nil || (!pushed && term.Opcode != 0x60) || (pushed && term.Opcode != 0x7c) {
		return nil, false
	}

	var s strings.Builder
	fmt.Fprintf(&s, "{const unsigned idx=sr_sc_word(cpu,0x%04xu), addr=idx+0x%04xu;\n", slot.Offset, field.Offset)
	s.WriteString("if(addr>0x1ffeu)goto slow;\n")
	if pushed {
		// The original PHX precedes *both* reads. Their words must be
		// disjoint from [sp-1,sp] to delay that write until after the test.
		fmt.Fprintf(&s, "if(sp<1u||sp>0x1fffu||(unsigned)sp-0x%04xu<=2u||(unsigned)sp-addr<=2u)goto slow;\n", slot.Offset)
	}
	s.WriteString("const uint16 value=sr_sc_word(cpu,addr);\n")
	test := "value"
	if branch.Mnemonic == "BNE" {
		test = "!value"
	}
	fmt.Fprintf(&s, "if(%s)goto slow;\n", test)
	marker := foldedUnknown
	if pushed {
		// PHX/PLX leave the saved bytes behind and S unchanged. PLX
		// restores the original X even if the first load overwrote it.
		s.WriteString("sr_sc_store(cpu,sp-1,x);")
		marker = foldedAdvance // cursor analysis knows this exact X + 2 suffix
	}
	if !pushed || index != ir.X {
		fmt.Fprintf(&s, "%s=(uint16)idx;", reg)
	}
	s.WriteString("a=value;")
	last := "a"
	if pushed {
		last = "x"
	}
	fmt.Fprintf(&s, "n=%s>>15;z=!%s;p=(uint8)((p&~0x82u)|(n<<7)|(z<<1));", last, last)
	if pushed {
		// INX changes the mirrors, not the cached P byte.
		s.WriteString("x=(uint16)(x+2u);n=x>>15;z=!x;")
	}
	s.WriteString("}")
	synthetic := &instruction{Opcode: 0xea, Mnemonic: marker, Address: uint32(p.Bank)<<16 | uint32(pc)}
	return &block{head: pc, ops: map[uint16]step{
		pc: {synthetic, s.String(), at},
		at: {term, "", at + uint16(term.Length)},
	}, edges: map[uint16]map[uint16]bool{}, cursors: map[uint16]map[uint16]uint16{}, loads: map[uint16]map[uint16]uint16{}}, true
}
