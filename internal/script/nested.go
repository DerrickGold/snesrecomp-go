package script

import (
	"fmt"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/lowering"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// One bounded trace, not a copy of every call/branch permutation. Bailouts
// restart the original handler, so no architectural writes may escape early.
const (
	nestedDepth  = 8
	nestedStores = 12
	nestedLength = 96
)

type nestedState struct {
	// A zero word is pushed data. A nonzero word identifies the exact
	// continuation of a JSR. A plain pull can consume either kind.
	stack               [nestedDepth]uint16
	depth, peak, stores int
	unwound             bool
	lastNZ              int // 1-based path position of the last cached N/Z writer
}

// Nested follows a wide short-call chain where a pull consumes an inner
// return address before an RTS returns to an outer owner. Ordinary handlers
// continue to use the existing script lowering. The caller guarantees the
// same bank, wide binary state and observer checks as Operation.
func Nested(p *Program, image rom.Image, pc uint16) (body string, jump uint16, ok bool) {
	if p == nil || p.Bank&0x40 != 0 {
		return "", 0, false
	}
	if _, ok := p.Entries[pc]; !ok {
		return "", 0, false
	}
	// The caller permits a mirrored DB. Restrict speculative table
	// reads to a mapped, complete upper half in either allowed bank.
	for _, bank := range []byte{p.Bank, p.Bank ^ 0x80} {
		if _, err := image.Slice(bank, 0x8000, 0x8000); err != nil {
			return "", 0, false
		}
	}
	q := planner{Program: p, image: image}
	path := make([]string, 0, nestedLength)
	visiting := map[uint16]bool{}
	budget := 512
	var visit func(uint16, nestedState) bool
	visit = func(at uint16, s nestedState) bool {
		if visiting[at] || len(path) >= nestedLength || budget <= 0 || len(p.Entries[at]) != 0 {
			return false
		}
		budget--
		i, d := p.Nodes[at], q.decode(at, 0)
		if i == nil || d == nil || i.Address != d.Address || i.M != 0 || i.X != 0 || i.Opcode != d.Opcode || i.Mode != d.Mode || i.Mnemonic != d.Mnemonic ||
			i.Length != d.Length || i.Operand != d.Operand || i.DispatchOpen || i.DispatchTerminal || i.DispatchReturn != nil || i.NativeReturnTable != nil ||
			i.Opcode != 0xfc && (len(i.DispatchEntries) != 0 || i.DispatchKind != "") {
			return false
		}
		visiting[at] = true
		defer delete(visiting, at)
		next := at + uint16(i.Length)
		follow := func(target uint16, code string) bool {
			path = append(path, code)
			if visit(target, s) {
				return true
			}
			path = path[:len(path)-1]
			return false
		}
		op := i.Mnemonic
		switch {
		case i.Opcode == 0x7c:
			if s.depth != 0 || !s.unwound {
				return false
			}
			// On success the only visible cached N/Z bits come from
			// the final pack. A failed guard observes the outer shadows.
			if s.lastNZ > 0 {
				path[s.lastNZ-1] += " p=(uint8)((p&~0x82u)|(n<<7)|(z<<1));"
			}
			body, jump = s.render(path), at
			return true
		case i.Opcode == 0x4c || i.Opcode == 0x80 || i.Opcode == 0x82:
			return follow(uint16(i.Operand), "")
		case conditional[op] != "":
			// Prefer the zero/equal or unsigned-low arm. This only chooses
			// code layout. Every chosen branch has a live predicate.
			want := conditional[op]
			taken, fall := uint16(i.Operand), next
			if op == "BNE" || op == "BCS" || op == "BMI" || op == "BVS" {
				taken, fall = fall, taken
				want = invertCondition(want)
			}
			return follow(taken, "if ("+invertCondition(want)+") goto slow;") || follow(fall, "if ("+want+") goto slow;")
		case op == "RTS" || pulls[op] != "":
			if s.depth == 0 {
				return false
			}
			s.depth--
			target := s.stack[s.depth]
			if op == "RTS" {
				return target != 0 && follow(target, "")
			}
			if target != 0 {
				// A discarded return must be nested in another proven call.
				outer := false
				for _, v := range s.stack[:s.depth] {
					outer = outer || v != 0
				}
				if !outer {
					return false
				}
				s.unwound = true
			}
			r := pulls[op]
			s.lastNZ = len(path) + 1
			return follow(next, fmt.Sprintf("%s=ns_stack[%d]; n=%s>>15; z=(%s==0);", r, s.depth, r, r))
		case pushes[op] != "" || op == "JSR":
			if s.depth >= nestedDepth {
				return false
			}
			value := pushes[op]
			s.stack[s.depth] = 0
			if op == "JSR" {
				if next == 0 {
					return false
				}
				value = fmt.Sprintf("0x%04xu", ir.CallFrameAt(uint32(at), false).Word)
				s.stack[s.depth] = next
			}
			push := fmt.Sprintf("ns_stack[%d]=%s;", s.depth, value)
			s.depth++
			s.peak = max(s.peak, s.depth)
			if op != "JSR" {
				return follow(next, push)
			}
			if i.Opcode == 0x20 {
				target := uint16(i.Operand)
				_, root := p.Entries[target]
				return root && follow(target, push)
			}
			// Table evidence is only a source of candidates. Check the
			// actual selector and target before using each specialization.
			count := len(i.DispatchEntries)
			base := int(i.Operand)
			if i.Opcode != 0xfc || i.DispatchKind != "short" || i.DispatchIndexReg != "X" || count == 0 || count > 128 || base < 0x8000 || base+count*2 > 65536 {
				return false
			}
			if _, err := image.Slice(p.Bank, uint16(base), count*2); err != nil {
				return false
			}
			seen := map[uint16]bool{}
			for j, addr := range i.DispatchEntries {
				target := uint16(addr)
				if seen[target] || addr>>16 != uint32(p.Bank) || q.word(base+2*j) != int(target) {
					continue
				}
				seen[target] = true
				if _, root := p.Entries[target]; !root {
					continue
				}
				guard := fmt.Sprintf("if ((x&1u) || x>=%du || cpu_read16(cpu,cpu->PB,0x%04xu+x)!=0x%04xu) goto slow;", 2*count, base, target)
				if follow(target, guard+" "+push) {
					return true
				}
			}
			return false
		default:
			code, ok := emitOperation(i, s.access, false)
			if !ok {
				return false
			}
			// Only a terminal SetNZ or Transfer writes both the cache
			// and the live flags. Comparisons and arithmetic update
			// the live flags but must preserve the prior cached bits.
			id := 0
			ops := lowering.Lower(i, func() ir.Value { id++; return ir.Value{ID: id} })
			for n, op := range ops {
				if ir.ReplacesPackedNZ(op) {
					if n != len(ops)-1 {
						return false
					}
					s.lastNZ = len(path) + 1
				}
			}
			return follow(next, code)
		}
	}
	if !visit(pc, nestedState{}) {
		return "", 0, false
	}
	return body, jump, true
}

func invertCondition(cond string) string {
	if cond[0] == '!' {
		return cond[1:]
	}
	return "!" + cond
}

// Restrict speculative accesses to low WRAM and ordinary upper-bank ROM.
// WRAM reads see the newest matching staged store. Partial word aliases are
// not forwarded. The whole stack image is disjoint from data on acceptance.
func (s *nestedState) access(seg ir.SegRef, value string, write bool) (string, bool) {
	if seg.Kind != ir.Direct && seg.Kind != ir.AbsoluteBank {
		return "", false
	}
	addr := fmt.Sprintf("0x%04xu", seg.Offset)
	if seg.Index != nil {
		switch *seg.Index {
		case ir.X:
			addr += " + x"
		case ir.Y:
			addr += " + y"
		default:
			return "", false
		}
	}
	if seg.Offset >= 0x8000 {
		if write || seg.Kind != ir.AbsoluteBank || seg.Offset > 0xfffe {
			return "", false
		}
		return fmt.Sprintf("if (%s>0xfffeu) goto slow; uint16 %s=cpu_read16(cpu,cpu->DB,%s);", addr, value, addr), true
	}
	if seg.Offset > 0x1ffe {
		return "", false
	}
	code := fmt.Sprintf("const unsigned ns_addr=%s; if (ns_addr>0x1ffeu || (ns_addr<=sp+2u && ns_addr+ns_bytes>=sp)) goto slow; ", addr)
	if write {
		if s.stores >= nestedStores {
			return "", false
		}
		// A memory shift has both a read and a write in this instruction.
		// Scope the destination address separately.
		code = "{ " + code + fmt.Sprintf("ns_w[%d].addr=(uint16)ns_addr; ns_w[%d].value=%s; }", s.stores, s.stores, value)
		s.stores++
	} else {
		code += fmt.Sprintf("uint16 %s=sr_sc_word(cpu,ns_addr);", value)
		if s.stores != 0 {
			code += fmt.Sprintf(" for(unsigned ns_j=%d;ns_j;){ --ns_j; unsigned ns_offset=ns_addr+1u-ns_w[ns_j].addr; if(ns_offset<3u){ if(ns_offset!=1u) goto slow; %s=ns_w[ns_j].value; break; }}", s.stores, value)
		}
	}
	return code, true
}

func (s nestedState) render(path []string) string {
	var b strings.Builder
	emit := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	emit("{ const unsigned ns_bytes=%du; if(sp<ns_bytes || sp>0x1ffdu) goto slow;", 2*s.peak)
	emit("uint16 ns_stack[%d];", s.peak)
	if s.stores > 0 {
		emit("struct {uint16 addr,value;} ns_w[%d];", s.stores)
	}
	b.WriteString(shadowScript(path))
	emit("for(unsigned ns_j=0;ns_j<%du;ns_j++) sr_sc_store(cpu,sp-1u-2u*ns_j,ns_stack[ns_j]);", s.peak)
	if s.stores > 0 {
		emit("for(unsigned ns_j=0;ns_j<%du;ns_j++) sr_sc_store(cpu,ns_w[ns_j].addr,ns_w[ns_j].value);", s.stores)
	}
	emit("}")
	return b.String()
}

func shadowScript(path []string) string {
	var b strings.Builder
	emit := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	// Shadow even the outer register locals. The slow label is owned by
	// the original handler and must never observe a partial operation.
	const regs = "axycnzvp"
	for _, r := range regs {
		emit("uint16 ns_%c=%c;", r, r)
	}
	emit("{")
	for _, r := range regs {
		emit("uint16 %c=ns_%c;", r, r)
	}
	for _, line := range path {
		if line != "" {
			emit("%s", line)
		}
	}
	for _, r := range regs {
		emit("ns_%c=%c;", r, r)
	}
	emit("}")
	for _, r := range regs {
		emit("%c=ns_%c;", r, r)
	}
	return b.String()
}

// A ladder scans a descriptor's word table, then uses the resulting byte
// offset to select another descriptor. The two direct-page pointers, one
// optional bit mask and a single indexed store can stay in locals. Indexed
// accesses share one X range guard, so alias checks are compile-time only.
type ladderState struct {
	base, table, bits int
	maxOffset, delta  int
	fixedLo, fixedHi  int
	write             int
	arm, oddField     bool
}

func (s *ladderState) direct(addr int) (string, bool) {
	if addr > 0x1ffe || s.write >= 0 && addr >= 0x100 {
		return "", false
	}
	if addr >= 0x100 {
		if s.fixedLo == 0 || addr < s.fixedLo {
			s.fixedLo = addr
		}
		s.fixedHi = max(s.fixedHi, addr)
	}
	for j, dp := range [...]int{s.base, s.table, s.bits} {
		if dp < 0 {
			continue
		}
		if addr == dp {
			return [...]string{"ld_base", "ld_table", "ld_bits"}[j], true
		}
		if addr == dp-1 || addr == dp+1 {
			return "", false
		}
	}
	return fmt.Sprintf("sr_sc_word(cpu,%du)", addr), true
}

func (s *ladderState) access(seg ir.SegRef, value string, write bool) (string, bool) {
	offset := int(seg.Offset)
	if seg.Index == nil && !write && (seg.Kind == ir.Direct || seg.Kind == ir.AbsoluteBank) {
		expr, ok := s.direct(offset)
		return fmt.Sprintf("uint16 %s=%s;", value, expr), ok
	}
	if seg.Index == nil {
		return "", false
	}
	if seg.Kind == ir.AbsoluteBank && *seg.Index == ir.Y && !write {
		return fmt.Sprintf("unsigned ld_addr=%du+y; if(ld_addr<0x8000u || ld_addr>0xfffeu) goto slow; uint16 %s=cpu_read16(cpu,cpu->DB,ld_addr);", offset, value), true
	}
	if seg.Kind != ir.Direct || *seg.Index != ir.X || offset > 255 {
		return "", false
	}
	index := offset + s.delta
	s.oddField = s.oddField || index&1 != 0
	s.maxOffset = max(s.maxOffset, index)
	if write {
		if s.arm || s.write >= 0 {
			return "", false
		}
		s.write = index
		return fmt.Sprintf("ld_result=%s;", value), true
	}
	if s.write >= 0 && index >= s.write-1 && index <= s.write+1 {
		return fmt.Sprintf("uint16 %s=ld_result;", value), index == s.write
	}
	return fmt.Sprintf("uint16 %s=sr_sc_word(cpu,ld_obj+%du);", value, index), true
}

// Ladder specializes a bounded, ascending stride-two indirect comparison
// loop. Like Nested, it requires the caller's wide binary mode, mirrored DB,
// zero direct page and disabled observers. Only the live X selects the final
// jump target. There is no table enumeration or guessed cursor advance.
func Ladder(p *Program, image rom.Image, pc uint16) (body string, jump uint16, ok bool) {
	q := planner{Program: p, image: image}
	return q.ladder(pc)
}

// A port may certify a source-aware entry hook as transparent. The bare
// Ladder API has no such contract. Interior hook boundaries stay opaque.
func (q *planner) ladder(pc uint16) (body string, jump uint16, ok bool) {
	p, image := q.Program, q.image
	if p == nil || p.Bank&0x40 != 0 || !q.permitted(pc) {
		return "", 0, false
	}
	if _, found := p.Entries[pc]; !found {
		return "", 0, false
	}
	for _, bank := range []byte{p.Bank, p.Bank ^ 0x80} {
		if _, err := image.Slice(bank, 0x8000, 0x8000); err != nil {
			return "", 0, false
		}
	}
	seen := map[uint16]bool{}
	read := func(at uint16) *instruction {
		if seen[at] || len(seen) >= 64 {
			return nil
		}
		seen[at] = true
		return q.ladderWord(at, at == pc)
	}
	// LDA abs,X / STA dp twice, LDY #-2 / LDA dp, then
	// INY / INY / CMP (dp),Y / BCC back. LDX dp starts the suffix.
	var ops [11]*instruction
	at := pc
	for j, op := range [...]byte{0xbd, 0x85, 0xbd, 0x85, 0xa0, 0xa5, 0xc8, 0xc8, 0xd1, 0x90, 0xa6} {
		i := read(at)
		if i == nil || i.Opcode != op {
			return "", 0, false
		}
		ops[j] = i
		at += uint16(i.Length)
	}
	s := ladderState{base: int(ops[1].Operand), table: int(ops[3].Operand), bits: -1, write: -1}
	if ops[4].Operand != 0xfffe || ops[8].Operand != ops[3].Operand || uint16(ops[9].Operand) != uint16(ops[6].Address) ||
		s.base >= s.table-1 && s.base <= s.table+1 {
		return "", 0, false
	}
	key, okKey := s.direct(int(ops[5].Operand))
	obj, okObj := s.direct(int(ops[10].Operand))
	if !okKey || !okObj {
		return "", 0, false
	}
	var path []string
	emit := func(format string, args ...any) { path = append(path, fmt.Sprintf(format, args...)) }
	lo, hi := min(ops[0].Operand, ops[2].Operand), max(ops[0].Operand, ops[2].Operand)
	emit("if (x+%du<0x8000u || x+%du>0xfffeu) goto slow;", lo, hi)
	emit("uint16 ld_base=cpu_read16(cpu,cpu->DB,x+%du), ld_table=cpu_read16(cpu,cpu->DB,x+%du);", ops[0].Operand, ops[2].Operand)
	// A larger table falls back without committing either pointer. Both
	// the loop and following ROM lookups reject a bank crossing or I/O.
	emit("a=%s; if(ld_table<0x8000u) goto slow;", key)
	emit("for(y=0;;y+=2){ if(y>=64u || ld_table+(unsigned)y>0xfffeu) goto slow; if(a>=cpu_read16(cpu,cpu->DB,ld_table+y)) break; }")
	// The successful CMP sets C. LDX overwrites NZ including their cached
	// bits. No earlier instruction affects V or another P bit.
	emit("uint16 ld_obj=%s; x=ld_obj; c=1; n=x>>15; z=!x;", obj)
	check := len(path)
	emit("")
	var end uint16
	var inElse bool
	var childGuard, childMax int
	var returnWord uint16
	for {
		if s.arm && at == end {
			emit("}")
			s.arm = false
		}
		i := read(at)
		if i == nil {
			return "", 0, false
		}
		next := at + uint16(i.Length)
		target := uint16(i.Operand)
		if s.arm && (next > end || next <= at) {
			return "", 0, false
		}
		switch {
		case conditional[i.Mnemonic] != "":
			if s.arm || target <= next {
				return "", 0, false
			}
			skip := invertCondition(conditional[i.Mnemonic])
			// Only a branch over exactly one short call can use the
			// guarded child. A replacement store after a call, an
			// unproven path or a second call still restarts the handler.
			if child := p.Nodes[next]; child != nil && child.Opcode == 0x20 {
				code := ""
				if childGuard == 0 {
					// The skipped arm must not inherit the child's larger
					// object window or alignment requirements.
					trial := s
					code = q.ladderChild(next, target, &trial)
					childMax = trial.maxOffset
				}
				if code == "" {
					emit("if (%s) goto slow;", skip)
				} else {
					emit("if (%s) {", skip)
					childGuard = len(path)
					returnWord = ir.CallFrameAt(uint32(next), false).Word
					emit("")
					emit("%s}", code)
				}
				next = target
			} else {
				emit("if (%s) {", skip)
				s.arm, end, inElse = true, target, false
			}
		case i.Opcode == 0x80 && s.arm && !inElse && next == end && target > end:
			inElse = true
			emit("} else {")
			end = target
		case i.Opcode == 0x4c && !s.arm:
			next = target
		case i.Opcode == 0x04: // TSB dp, possibly in either arm of a diamond
			dp := int(target)
			if s.bits < 0 {
				if _, ok := s.direct(dp); !ok || dp == s.base || dp == s.table {
					return "", 0, false
				}
				s.bits = dp
			}
			if s.bits != dp {
				return "", 0, false
			}
			emit("z=((ld_bits&a)==0);ld_bits|=a;ld_dirty=1;")
		case i.Opcode == 0xbe: // LDX abs,Y / JMP (abs,X)
			term := read(next)
			if s.arm || term == nil || term.Opcode != 0x7c || s.write < 0 {
				return "", 0, false
			}
			code, ok := operation(i, s.access)
			if !ok {
				return "", 0, false
			}
			emit("%s", code)
			// No descriptor, mask or indexed store may clobber the caller's
			// live short return at sp+1 and sp+2. The guarded X range
			// excludes every possible direct-page word and bank wrap.
			alignment := ""
			if !s.oddField {
				// One entry guard replaces per-word alignment checks.
				alignment = "(ld_obj&1u) || "
			}
			path[check] = fmt.Sprintf("if(%sld_obj<0x101u || ld_obj>%du || sp<=%du || sp>0x1ffdu || ld_obj+%du-sp<=2u) goto slow; uint16 ld_result;", alignment, 0x1ffe-s.maxOffset, max(s.bits, s.base, s.table), s.write)
			emit("if(x+%du<0x8000u || x+%du>0xfffeu) goto slow;", term.Operand, term.Operand)
			if s.bits >= 0 {
				path[check] += fmt.Sprintf("uint16 ld_bits=sr_sc_word(cpu,%du); unsigned ld_dirty=0;", s.bits)
			}
			if childGuard != 0 {
				path[check] += " unsigned ld_pushed=0;"
				path[childGuard] = s.ladderStackGuard(childMax)
				emit("if(ld_pushed) sr_sc_store(cpu,sp-1u,0x%04xu);", returnWord)
			}
			emit("sr_sc_store(cpu,%du,ld_base); sr_sc_store(cpu,%du,ld_table); sr_sc_store(cpu,ld_obj+%du,ld_result);", s.base, s.table, s.write)
			if s.bits >= 0 {
				emit("if(ld_dirty) sr_sc_store(cpu,%du,ld_bits);", s.bits)
			}
			return "{\n" + shadowScript(path) + "}\n", next, true
		default:
			switch i.Mnemonic {
			case "INX":
				if s.arm {
					return "", 0, false
				}
				s.delta++
				s.maxOffset = max(s.maxOffset, s.delta)
			case "LDA", "STA", "SEC", "CLC", "ADC", "SBC", "BIT", "AND", "ORA", "EOR", "CMP", "XBA", "LSR", "ROR", "ASL", "ROL", "TAY", "TYA":
			default:
				return "", 0, false
			}
			// The terminal LDX abs,Y overwrites cached NZ on every
			// successful arm. All other exits restore the entry state.
			code, ok := emitOperation(i, s.access, false)
			if !ok {
				return "", 0, false
			}
			emit("%s", code)
		}
		at = next
	}
}
