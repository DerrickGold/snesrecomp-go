package script

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Require the exact wide instruction in both the IR and the input image.
// Only the public ladder entry can have a separately certified hook.
func (q *planner) ladderWord(at uint16, entry bool) *instruction {
	if !entry && len(q.Entries[at]) != 0 {
		return nil
	}
	i, d := q.Nodes[at], q.decode(at, 0)
	if i == nil || d == nil || i.Address != d.Address || i.M != 0 || i.X != 0 || i.Opcode != d.Opcode || i.Mode != d.Mode ||
		i.Length != d.Length || i.Operand != d.Operand || i.Mnemonic != d.Mnemonic || i.DispatchOpen || i.DispatchTerminal ||
		i.DispatchReturn != nil || i.NativeReturnTable != nil || len(i.DispatchEntries) != 0 || i.DispatchKind != "" {
		return nil
	}
	return i
}

// ladderChild proves one bounded read-only path through a conditional
// short call. Any other path restarts the entire handler, including its
// branch, before the staged pointers, result or JSR word escape.
func (q *planner) ladderChild(site, resume uint16, s *ladderState) string {
	call := q.ladderWord(site, false)
	if call == nil || call.Opcode != 0x20 || int(site)+3 != int(resume) {
		return ""
	}
	pc := uint16(call.Operand)
	if _, ok := q.Entries[pc]; !ok {
		return ""
	}
	first := q.ladderWord(pc, false)
	if first == nil || (first.Opcode != 0xb5 && first.Opcode != 0xa5) {
		return ""
	}
	budget := 64
	var visit func(uint16, int, bool, ladderState) (string, bool)
	visit = func(at uint16, count int, constant bool, trial ladderState) (string, bool) {
		if budget == 0 || count > 20 {
			return "", false
		}
		budget--
		i := q.ladderWord(at, false)
		if i == nil {
			return "", false
		}
		if i.Opcode == 0x60 {
			if !constant {
				return "", false
			}
			*s = trial
			return "", true
		}
		next := at + uint16(i.Length)
		if next <= at {
			return "", false
		}
		if branch := conditional[i.Mnemonic]; branch != "" {
			target := uint16(i.Operand)
			if target > at {
				if rest, ok := visit(target, count+1, false, trial); ok {
					return fmt.Sprintf("if (%s) goto slow;\n", invertCondition(branch)) + rest, true
				}
			}
			if rest, ok := visit(next, count+1, false, trial); ok {
				return fmt.Sprintf("if (%s) goto slow;\n", branch) + rest, true
			}
			return "", false
		}
		// Preserve both indices and disallow stack, status, nested calls,
		// and every store (including memory read/modify/write variants).
		switch i.Mnemonic {
		case "LDA", "CMP", "CPX", "CPY", "BIT", "AND", "ORA", "EOR", "ASL", "LSR":
		default:
			return "", false
		}
		memory := func(seg ir.SegRef, value string, write bool) (string, bool) {
			if write || seg.Kind != ir.Direct {
				return "", false
			}
			return trial.access(seg, value, false)
		}
		code, ok := emitOperation(i, memory, false)
		if !ok {
			return "", false
		}
		rest, ok := visit(next, count+1, i.Opcode == 0xa9, trial)
		if !ok {
			return "", false
		}
		return code + "\n" + rest, true
	}
	code, ok := visit(pc, 0, false, *s)
	if !ok {
		return ""
	}
	return code
}

// JSR writes [sp-1,sp]. Exclude the direct page (including a word at
// $ff), the complete indexed range, and any other fixed WRAM words read
// by the handler. The guard runs only on the arm executing the call.
func (s ladderState) ladderStackGuard(childMax int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "if(sp<0x102u || (unsigned)sp-ld_obj<=%du", max(childMax, s.maxOffset)+2)
	if childMax > s.maxOffset {
		fmt.Fprintf(&b, " || ld_obj>%du", 0x1ffe-childMax)
	}
	if s.fixedLo != 0 {
		fmt.Fprintf(&b, " || sp-%du<=%du", s.fixedLo, s.fixedHi-s.fixedLo+2)
	}
	b.WriteString(") goto slow; ld_pushed=1;")
	return b.String()
}
