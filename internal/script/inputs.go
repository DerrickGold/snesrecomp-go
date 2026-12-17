package script

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// inputCode handles a folded byte command where the object index is
// already live. A miss must execute the ordinary SEP step in place: the
// preceding part of the handler may already have had effects.
func (p *planner) inputCode(b *block, at uint16, prefix string) string {
	first := b.ops[at]
	if !p.DSP1 || first.i == nil || first.i.Opcode != 0xe2 || first.i.Operand != 0x20 ||
		!validInstruction(first.i, 0, 0) || at > 0xfff6 || first.next != at+9 {
		return ""
	}
	// Recover the narrow instructions from the ROM, not the folded C.
	ld, sta, rep := p.decode(at+2, 1), p.decode(at+4, 1), p.decode(at+7, 1)
	if !p.permitted(at+2) || !p.permitted(at+4) || !p.permitted(at+7) ||
		ld == nil || ld.Opcode != 0xa9 || ld.Operand != 6 ||
		sta == nil || sta.Opcode != 0x8d || sta.Operand != 0x6000 ||
		rep == nil || rep.Opcode != 0xc2 || rep.Operand != 0x20 {
		return ""
	}
	// Three wide LDA / ASL A* / STA groups. Never cross a branch,
	// opaque step, index change, or another bus transaction.
	ins := []*instruction{sta, rep}
	pc := first.next
	words, needLoad, indexed := 0, true, false
	for len(ins) < 36 && words < 3 {
		st := b.ops[pc]
		i := st.i
		if !validInstruction(i, 0, 0) || i.Address != uint32(p.Bank)<<16|uint32(pc) ||
			st.next <= pc || st.next != pc+uint16(i.Length) || !p.permitted(pc) {
			return ""
		}
		switch {
		case needLoad && (i.Opcode == 0xb5 || i.Opcode == 0xa9):
			indexed = indexed || i.Opcode == 0xb5
			needLoad = false
		case !needLoad && i.Opcode == 0x0a:
		case !needLoad && i.Opcode == 0x8d && i.Operand == 0x6000:
			words++
			needLoad = true
		default:
			return ""
		}
		ins = append(ins, i)
		pc = st.next
	}
	// Reuse the IR proof for the command byte, guarded local payload
	// and exactly three ordered word transfers, ending on a port write.
	if words != 3 || b.ops[pc].i == nil || !projectionPorts(ins) {
		return ""
	}

	var s strings.Builder
	guard := "x<0x1f00u"
	if indexed {
		guard += " && !(x&1u)"
	}
	fmt.Fprintf(&s, "#ifdef SNESRECOMP_DSP1_DIRECT_PROJECTION\nif (%s) {\n", guard)
	// The helper checks cpu->X. Restore its caller's mirror even when
	// the cart declines. The local X is unchanged throughout the packet.
	s.WriteString(`const uint16 sc_saved_x=cpu->X;
cpu->X=x;
struct Dsp1 *sc_device=sr_dsp1_project06_begin(cpu,6);
cpu->X=sc_saved_x;
if(sc_device){
uint16 sc_in0,sc_in1,sc_in2;
`)
	// REP packs the entry flags after LDA #6 (N=Z=0). The first wide
	// LDA overwrites A,N,Z. Subsequent shifts leave cached P alone.
	s.WriteString("p=(uint8)((v<<6)|(cpu->_flag_I<<2)|c);\n")
	n := 0
	memory := func(seg ir.SegRef, value string, write bool) (string, bool) {
		if write {
			if !ir.DSP1DataPort(seg) || n >= 3 {
				return "", false
			}
			n++
			return fmt.Sprintf("sc_in%d=%s;", n-1, value), true
		}
		if seg.Kind != ir.Direct || seg.Index == nil || *seg.Index != ir.X || seg.Offset > 255 {
			return "", false
		}
		read := "sr_sc_even"
		if seg.Offset&1 != 0 {
			read = "sr_sc_odd"
		}
		return fmt.Sprintf("uint16 %s=%s(cpu,x+%du);", value, read, seg.Offset), true
	}
	for _, i := range ins[2:] {
		code, ok := operation(i, memory)
		if !ok {
			return ""
		}
		s.WriteString(code)
		s.WriteByte('\n')
	}
	if n != 3 {
		return ""
	}
	fmt.Fprintf(&s, "sr_dsp1_project06_submit(sc_device,sc_in0,sc_in1,sc_in2);\ngoto %s%04x;\n}}\n#endif\n", prefix, pc)
	return s.String()
}
