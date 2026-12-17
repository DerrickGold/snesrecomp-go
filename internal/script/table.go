package script

import (
	"fmt"
	"math/bits"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// tableCode adds a guarded edge. A miss falls through to the original
// instruction with all live state intact, even on a mid-handler entry.
func (p *planner) tableCode(b *block, at uint16, prefix string) string {
	st := b.ops[at]
	if st.i == nil || p.Bank&0x40 != 0 {
		return ""
	}
	if st.i.Opcode == 0xd1 {
		return p.thresholdCode(b, at, prefix)
	}
	if n := len(b.loads[at]); n > 4 && n <= 32 {
		return p.strideCode(b, at, prefix)
	}
	return ""
}

// The entry check allows either DB mirror. Never fold a read outside
// the immutable window or one that differs between the two mappings.
func (p *planner) tableWord(addr int) int {
	w := p.word(addr)
	other := planner{Program: &Program{Bank: p.Bank ^ 0x80}, image: p.image}
	if w < 0 || other.word(addr) != w {
		return -1
	}
	return w
}

func (p *planner) strideCode(b *block, at uint16, prefix string) string {
	st := b.ops[at]
	i := st.i
	if !validInstruction(i, 0, 0) || st.next != at+3 || b.ops[st.next].i == nil ||
		(i.Mnemonic != "LDA" && i.Mnemonic != "LDX" && i.Mnemonic != "LDY") ||
		(i.Mode != cpu65816.ABSX && i.Mode != cpu65816.ABSY) {
		return ""
	}
	idx := "x"
	if i.Mode == cpu65816.ABSY {
		idx = "y"
	}
	vals := b.loads[at]
	k := keys(vals)
	stride := k[1] - k[0]
	if stride&(stride-1) != 0 {
		return ""
	}
	same := true
	var data strings.Builder
	for j, v := range k {
		if (j > 0 && v-k[j-1] != stride) || p.tableWord(int(i.Operand)+int(v)) != int(vals[v]) {
			return ""
		}
		same = same && vals[v] == vals[k[0]]
		fmt.Fprintf(&data, "0x%04xu,", vals[v])
	}
	read := fmt.Sprintf("0x%04xu", vals[k[0]])
	var s strings.Builder
	fmt.Fprintf(&s, "{unsigned sc_ix=(unsigned)%s-0x%04xu; if(sc_ix<=%du && !(sc_ix&%du)) {", idx, k[0], k[len(k)-1]-k[0], stride-1)
	if !same {
		fmt.Fprintf(&s, "static const uint16 sc_row[]={%s};", data.String())
		read = fmt.Sprintf("sc_row[sc_ix>>%d]", bits.TrailingZeros16(stride))
	}
	code, ok := operation(i, func(_ ir.SegRef, value string, write bool) (string, bool) {
		return "uint16 " + value + "=" + read + ";", !write
	})
	if !ok {
		return ""
	}
	fmt.Fprintf(&s, "%s goto %s%04x;}}\n", code, prefix, st.next)
	return s.String()
}

// Match either ordering of CMP (dp),Y / INY / INY / BCC back.
// The preceding indexed load and pointer store nominate a table. Only
// the live pointer and Y at CMP authorize skipping any instructions.
func (p *planner) thresholdCode(b *block, at uint16, prefix string) string {
	if at < 12 || at > 0xfff9 {
		return ""
	}
	match := func(pc uint16, opcode byte, size uint16) bool {
		st := b.ops[pc]
		return st.i != nil && st.i.Opcode == opcode && st.next == pc+size && validInstruction(st.i, 0, 0)
	}
	if !match(at, 0xd1, 2) {
		return ""
	}
	first, inc := at, at+2
	post := match(inc, 0xc8, 1)
	if !post {
		first, inc = at-2, at-2
	}
	back := b.ops[first+4]
	if !match(inc, 0xc8, 1) || !match(inc+1, 0xc8, 1) || back.i == nil ||
		back.i.Opcode != 0x90 || back.i.Mnemonic != "BCC" || back.i.Operand != uint32(first) ||
		back.next != first+6 || b.ops[back.next].i == nil {
		return ""
	}
	dp := b.ops[at].i.Operand
	row := first - 10
	if (!match(row, 0xbd, 3) && !match(row, 0xb9, 3)) || !match(row+3, 0x85, 2) ||
		b.ops[row+3].i.Operand != dp || !match(row+5, 0xa0, 3) || !match(row+8, 0xa5, 2) {
		return ""
	}
	ptr := -1
	for index, value := range b.loads[row] {
		if (ptr >= 0 && int(value) != ptr) || p.tableWord(int(b.ops[row].i.Operand)+int(index)) != int(value) {
			return ""
		}
		ptr = int(value)
	}
	// A zero terminator guarantees success for every unsigned 16-bit A.
	var words []uint16
	for j := 0; j < 32; j++ {
		w := p.tableWord(ptr + 2*j)
		if w < 0 || (j > 0 && w >= int(words[j-1])) {
			return ""
		}
		words = append(words, uint16(w))
		if w == 0 {
			break
		}
	}
	if len(words) < 3 || words[len(words)-1] != 0 {
		return ""
	}
	var s strings.Builder
	fmt.Fprintf(&s, "if(!y && sr_sc_word(cpu,0x%02xu)==0x%04xu){", dp, ptr)
	emitThreshold(&s, words, post)
	fmt.Fprintf(&s, "c=1; goto %s%04x;}\n", prefix, back.next)
	return s.String()
}

// Quantized thresholds need one small lookup. For pre-increment scans the
// low byte is the final Y and the high byte supplies the last CMP operand.
// For arbitrary word thresholds retain the bounded search over local ROM.
func emitThreshold(s *strings.Builder, words []uint16, post bool) {
	var mask uint16
	for _, v := range words {
		mask |= v
	}
	shift := bits.TrailingZeros16(mask)
	if words[0] <= 255 && words[0]>>shift <= 32 {
		kind := "uint16"
		if post {
			kind = "uint8"
		}
		fmt.Fprintf(s, "static const %s sc_rank[]={", kind)
		j := len(words) - 1
		for key := 0; key <= int(words[0]); key += 1 << shift {
			for j > 0 && int(words[j-1]) <= key {
				j--
			}
			entry := int(words[j])<<8 | j*2
			if post {
				entry = 2 * (j + 1)
			}
			fmt.Fprintf(s, "%du,", entry)
		}
		fmt.Fprintf(s, "}; uint16 sc_hit=sc_rank[(a<%du?a:%du)>>%d];y=(uint8)sc_hit;", words[0], words[0], shift)
		if !post {
			s.WriteString("uint16 sc_limit=sc_hit>>8;")
		}
	} else {
		s.WriteString("static const uint16 sc_limits[]={")
		for _, v := range words {
			fmt.Fprintf(s, "%du,", v)
		}
		s.WriteString("}; unsigned sc_j=0; while(a<sc_limits[sc_j])++sc_j; y=(uint16)(2*sc_j);")
		if post {
			s.WriteString("y+=2;")
		} else {
			s.WriteString("uint16 sc_limit=sc_limits[sc_j];")
		}
	}
	// Neither CMP nor INY updates the separate cached P byte. A post-
	// increment ends with a non-zero Y <=64. Otherwise CMP supplies NZ.
	if post {
		s.WriteString("n=z=0;")
	} else {
		s.WriteString("n=(uint16)(a-sc_limit)>>15;z=(a==sc_limit);")
	}
}
