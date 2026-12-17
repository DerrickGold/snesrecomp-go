package script

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
)

// resultCode consumes a ready status poll and three DSP-1 output words.
// The helper proves the actual cart, DB, observers and device phase. A
// decline falls through to the ordinary status read with no effects.
func (p *planner) resultCode(b *block, at uint16, prefix string) string {
	return p.emitResults(b, at, prefix, nil, nil)
}

func (p *planner) emitResults(b *block, at uint16, prefix string, dead, guarded map[uint16]bool) string {
	i := b.ops[at].i
	if !p.DSP1 || i == nil || i.Opcode != 0xaf || i.Operand != 0x7000 || at > 0xfff9 {
		return ""
	}
	var r projectionResults
	var body strings.Builder
	pc := at
	for range 32 {
		st := b.ops[pc]
		i := st.i
		if i == nil || i.Address != uint32(p.Bank)<<16|uint32(pc) || i.M != 0 || i.X != 0 ||
			st.next <= pc || st.next != pc+uint16(i.Length) {
			return ""
		}
		// The planner decoded relative targets to absolute PCs. Admit
		// only the status backedge and forward joins within this block.
		if pc == at+4 || i.Opcode == 0x80 {
			if i.Mode != cpu65816.REL || i.Length != 2 || i.DispatchOpen || i.DispatchTerminal ||
				i.DispatchKind != "" || i.DispatchReturn != nil || i.NativeReturnTable != nil || len(i.DispatchEntries) != 0 {
				return ""
			}
			if pc == at+4 {
				if i.Opcode != 0x10 || i.Mnemonic != "BPL" || i.Operand != uint32(at) {
					return ""
				}
				pc = st.next
			} else {
				if i.Mnemonic != "BRA" || i.Operand > 0xffff || i.Operand-uint32(st.next) > 127 {
					return ""
				}
				pc = uint16(i.Operand)
			}
			continue
		}
		before := r.words
		code, ok := r.instruction(i, !dead[pc])
		if !ok {
			return ""
		}
		// The entry proof stays live through a response: X is unchanged,
		// and every WRAM operation remains in the same guest order.
		if guarded[pc] && before == r.words {
			code = st.code
		}
		body.WriteString(code)
		body.WriteByte('\n')
		pc = st.next
		if r.words == 4 && b.ops[pc].i != nil {
			guard := ""
			if r.indexed {
				guard = fmt.Sprintf("x<=0x%04xu && ", 0x1ffe-r.maxOffset)
			}
			return fmt.Sprintf("#ifdef SNESRECOMP_DSP1_DIRECT_PROJECTION\n{uint16 sc_result[4]; if (%ssr_dsp1_project06_results(cpu,sc_result)) {\n%sgoto %s%04x;\n}}\n#endif\n", guard, body.String(), prefix, pc)
		}
	}
	return ""
}

type projectionResults struct {
	words     int
	indexed   bool
	maxOffset uint32
}

// Reordering device reads ahead of the guest arithmetic is safe only if
// all intervening accesses are local. ProjectionPayloadSafe also proves X
// stays live, so a single bounds test covers every indexed word. Keep all
// WRAM operations in guest order, including partial aliases.
func (r *projectionResults) instruction(i *instruction, cacheNZ bool) (string, bool) {
	if !validInstruction(i, 0, 0) {
		return "", false
	}
	id := 0
	for _, op := range lowering.Lower(i, func() ir.Value { id++; return ir.Value{ID: id} }) {
		if read, ok := op.(ir.Read); ok && read.Width == 2 {
			s := read.Seg
			if ir.IsDSP1ProjectionRead(read) && (ir.DSP1DataPort(s) || (s.Kind == ir.Long && *s.Bank == 0 && s.Offset == 0x7000)) {
				continue
			}
			// Unindexed long reads may explicitly name bank-zero WRAM.
			if s.Kind == ir.Long && s.Bank != nil && *s.Bank == 0 && s.Offset <= 0x1ffe && s.Index == nil &&
				s.AddressParameter == nil && read.SitePC == 0 && read.SiteParameter == nil {
				continue
			}
		}
		if !ir.ProjectionPayloadSafe(op) {
			return "", false
		}
	}
	return emitOperation(i, r.access, cacheNZ)
}

func (r *projectionResults) access(s ir.SegRef, value string, write bool) (string, bool) {
	if ir.DSP1DataPort(s) || s.Kind == ir.Long && s.Offset == 0x7000 {
		if write || r.words >= 4 || (r.words == 0) != (s.Kind == ir.Long) {
			return "", false
		}
		code := fmt.Sprintf("uint16 %s=sc_result[%d];", value, r.words)
		r.words++
		return code, true
	}
	addr := fmt.Sprintf("%du", s.Offset)
	if s.Index != nil {
		r.indexed = true
		r.maxOffset = max(r.maxOffset, s.Offset)
		addr = "x+" + addr
	}
	if write {
		return fmt.Sprintf("sr_sc_store(cpu,%s,%s);", addr, value), true
	}
	return fmt.Sprintf("uint16 %s=sr_sc_word(cpu,%s);", value, addr), true
}
