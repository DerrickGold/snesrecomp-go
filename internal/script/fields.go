package script

import (
	"fmt"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// A provenance fact is an immutable copy of a single word of the direct page
// as it was on entry. The pointer itself may become stale after a store. The
// index still has that value until an instruction changes it.
type fields struct {
	x, y  int
	entry bool
}

func (f fields) meet(g fields) fields {
	if g.x != f.x {
		f.x = -1
	}
	if g.y != f.y {
		f.y = -1
	}
	f.entry = f.entry && g.entry
	return f
}
func (f fields) advance(i *instruction) fields {
	// Lose entry memory facts even on a potentially observable bus read.
	switch i.Mode {
	case cpu65816.IMM, cpu65816.IMP, cpu65816.ACC, cpu65816.DP, cpu65816.REL, cpu65816.REL16:
	case cpu65816.ABS:
		if i.Operand > 0x1ffe {
			f.entry = false
		}
	default:
		f.entry = false
	}
	switch i.Mnemonic {
	case "LDX", "LDY":
		slot := -1
		if f.entry && i.Mode == cpu65816.DP {
			slot = int(i.Operand)
		}
		if i.Mnemonic == "LDX" {
			f.x = slot
		} else {
			f.y = slot
		}
	case "TXY":
		f.y = f.x
	case "TYX":
		f.x = f.y
	case "INX", "DEX", "PLX", "TAX":
		f.x = -1
	case "INY", "DEY", "PLY", "TAY":
		f.y = -1
	case "JSR", "SEP", foldedAdvance, foldedUnknown:
		f = fields{-1, -1, false}
	case "STA", "STX", "STY", "STZ", "TSB", "TRB", "INC", "DEC", "ASL", "ROL", "ROR", "LSR", "PHX", "PHY", "PHA":
		f.entry = false
	}
	return f
}
func (b *block) fieldGuards() string {
	return b.prepareFields(b.deadCachedNZ(), nil)
}

// Share the exact scalar proof with other rewrites of the same operation.
// The field access is valid only under the guard emitted at this block's entry.
func (b *block) prepareFields(dead, guarded map[uint16]bool) string {
	b.trimStatus(dead)
	if len(b.ops) < 4 {
		return ""
	}
	todo := []uint16{b.head}
	in := map[uint16]fields{b.head: {-1, -1, true}}
	add := func(pc uint16, f fields) {
		if _, ok := b.ops[pc]; !ok {
			return
		}
		if prior, ok := in[pc]; ok {
			f = f.meet(prior)
			if f == prior {
				return
			}
		}
		in[pc] = f
		todo = append(todo, pc)
	}
	for len(todo) > 0 {
		at := todo[0]
		todo = todo[1:]
		st := b.ops[at]
		i := st.i
		f := in[at].advance(i)
		// A folded sequence can have additional writes and index changes.
		if st.next != at+uint16(i.Length) {
			f = fields{-1, -1, false}
		}
		switch i.Opcode {
		case 0x60, 0x7c:
		case 0x4c, 0x80, 0x82:
			add(uint16(i.Operand), f)
		default:
			if conditional[i.Mnemonic] != "" {
				add(uint16(i.Operand), f)
			}
			add(st.next, f)
		}
	}
	type group struct {
		uses map[uint16]string
		max  uint32
	}
	groups := map[uint16]*group{}
	for at, f := range in {
		i := b.ops[at].i
		if i.Mode != cpu65816.DPX && i.Mode != cpu65816.DPY && i.Mode != cpu65816.ABSX && i.Mode != cpu65816.ABSY || i.Operand > 255 {
			continue
		}
		slot := f.x
		if i.Mode == cpu65816.DPY || i.Mode == cpu65816.ABSY {
			slot = f.y
		}
		if slot < 0 {
			continue
		}
		code, ok := emitOperation(i, func(seg ir.SegRef, v string, write bool) (string, bool) {
			if seg.Index == nil || seg.Offset != i.Operand || seg.Kind != ir.Direct && seg.Kind != ir.AbsoluteBank {
				return "", false
			}
			idx := "x"
			if *seg.Index == ir.Y {
				idx = "y"
			} else if *seg.Index != ir.X {
				return "", false
			}
			read, store := "sr_sc_even", "sr_sc_put"
			if seg.Offset&1 != 0 {
				read, store = "sr_sc_odd", "sr_sc_put_odd"
			}
			if write {
				return fmt.Sprintf("%s(cpu,%s+%du,%s);", store, idx, seg.Offset, v), true
			}
			return fmt.Sprintf("uint16 %s=%s(cpu,%s+%du);", v, read, idx, seg.Offset), true
		}, !dead[at])
		if !ok {
			continue
		}
		g := groups[uint16(slot)]
		if g == nil {
			g = &group{uses: map[uint16]string{}}
			groups[uint16(slot)] = g
		}
		g.uses[at] = code
		if i.Operand > g.max {
			g.max = i.Operand
		}
	}
	guard := ""
	for _, slot := range keys(groups) {
		g := groups[slot]
		if len(g.uses) < 2 {
			continue
		}
		guard += fmt.Sprintf("{const unsigned base=sr_sc_word(cpu,0x%04xu); if((base&1u)||base>0x%04xu)goto slow;}\n", slot, 0x1ffe-g.max)
		for at, code := range g.uses {
			if guarded != nil {
				guarded[at] = true
			}
			st := b.ops[at]
			st.code = code
			b.ops[at] = st
		}
	}
	return guard
}
