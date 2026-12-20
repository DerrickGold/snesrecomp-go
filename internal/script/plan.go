package script

import (
	"fmt"
	"sort"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// Config is the boundary contract with an external short-call owner. All
// handler bodies, pointers and control transfers come from the program.
// Transparent lists existing conditional hooks explicitly certified by the
// port to accelerate (rather than replace the semantics of) guest code.
type Config struct {
	Automatic                         bool // Unknown hooks always use the public wrapper.
	Sites, Heads                      []uint16
	Transparent, Leaves, ReturnLeaves []string
	DSP1                              bool
}

type instruction = cpu65816.Instruction
type step struct {
	i    *instruction
	code string
	next uint16
}

// Synthetic regions summarize their cursor effect explicitly. Never
// attribute a cursor advance to an ordinary guest NOP.
const (
	foldedAdvance = "folded-advance-two"
	foldedUnknown = "folded-unknown"
)

type block struct {
	head    uint16
	ops     map[uint16]step
	edges   map[uint16]map[uint16]bool
	cursors map[uint16]map[uint16]uint16
	loads   map[uint16]map[uint16]uint16
}
type layer struct {
	blocks map[uint16]*block
}
type planner struct {
	*Program
	image rom.Image
	Config
	roots map[uint16]uint16
	// Candidate positions after an opaque body. Only the exact reentry
	// test can turn these into usable facts. They never admit new calls.
	rejoins  map[uint16]map[uint16]bool
	layers   [2]layer
	failures map[uint16]string
}

func has(a []string, v string) bool {
	for _, s := range a {
		if s == v {
			return true
		}
	}
	return false
}
func keys[T any](m map[uint16]T) []uint16 {
	a := make([]uint16, 0, len(m))
	for k := range m {
		a = append(a, k)
	}
	sort.Slice(a, func(i, j int) bool { return a[i] < a[j] })
	return a
}
func (p *planner) word(x int) int {
	if x < 0x8000 || x > 0xfffe {
		return -1
	}
	b, e := p.image.Slice(p.Bank, uint16(x), 2)
	if e != nil {
		return -1
	}
	return int(b[0]) | int(b[1])<<8
}
func (p *planner) leaf(pc uint16) bool {
	o := p.Entries[pc]
	if len(o) != 1 {
		return false
	}
	f := strings.Split(o[0], ":")
	return len(f) == 4 && f[0] == "hle_func_if" && f[3] == "source" && (p.Automatic || has(p.Leaves, f[1]) || has(p.ReturnLeaves, f[1]))
}

// Only terminal hooks with no further indirect successors may be
// linked from an open transfer without introducing new cycles.
func (p *planner) terminalLeaf(b *block) bool {
	seen := false
	for _, st := range b.ops {
		if st.i.Opcode == 0xfc || st.i.Opcode == 0x7c {
			return false
		}
		if st.i.Opcode == 0x4c && p.leaf(uint16(st.i.Operand)) {
			seen = true
		}
	}
	return seen
}

// Eligible handoff after an intentionally opaque hook. Keep this small
// by considering only indexed subroutines and proven two-step exits.
func (b *block) callbackOrExit() bool {
	if b.shortTail() {
		return true
	}
	for _, st := range b.ops {
		if st.i.Opcode == 0xfc {
			return true
		}
	}
	return false
}
func (b *block) shortTail() bool {
	if len(b.ops) != 2 {
		return false
	}
	st := b.ops[b.head]
	return st.i.Opcode == 0xea && st.i.Mnemonic == foldedAdvance && st.code != "" && b.ops[st.next].i != nil && b.ops[st.next].i.Opcode == 0x7c
}
func (p *planner) permitted(pc uint16) bool {
	if p.Automatic {
		return len(p.Entries[pc]) == 0
	}
	for _, s := range p.Entries[pc] {
		f := strings.Split(s, ":")
		if len(f) != 4 || f[0] != "hle_func_if" || f[3] != "source" || !has(p.Transparent, f[1]) {
			return false
		}
	}
	return true
}
func (p *planner) decode(pc uint16, m uint8) *instruction {
	off, err := p.image.Offset(p.Bank, pc)
	if err != nil {
		return nil
	}
	i, err := cpu65816.DecodeMapped(p.image, nil, off, pc, p.Bank, m, 0)
	if err != nil || i == nil || int(pc)+int(i.Length) > 65536 {
		return nil
	}
	i.M = m
	i.X = 0
	return i
}
func (p *planner) projection(pc uint16) (string, uint16) {
	var ins []*instruction
	m := uint8(0)
	for len(ins) < 52 {
		if !p.permitted(pc) {
			break
		}
		i := p.decode(pc, m)
		if i == nil {
			break
		}
		if m == 0 && (p.Nodes[pc] == nil || !validInstruction(p.Nodes[pc], 0, 0) || p.Nodes[pc].Opcode != i.Opcode || p.Nodes[pc].Operand != i.Operand) {
			break
		}
		ins = append(ins, i)
		if i.Opcode == 0xe2 {
			m = 1
		}
		if i.Opcode == 0xc2 {
			m = 0
		}
		if i.Opcode == 0x7c || i.Opcode == 0x60 {
			break
		}
		pc += uint16(i.Length)
	}
	code, n := alignedProjection(ins)
	if n == 0 {
		return "", 0
	}
	return code, uint16(ins[n-1].Address) + uint16(ins[n-1].Length)
}

var conditional = map[string]string{"BNE": "!z", "BEQ": "z", "BPL": "!n", "BMI": "n", "BCS": "c", "BCC": "!c", "BVC": "!v", "BVS": "v"}
var pushes = map[string]string{"PHX": "x", "PHY": "y", "PHA": "a"}
var pulls = map[string]string{"PLX": "x", "PLY": "y", "PLA": "a"}

// Preserve dispatch, M/X boundaries and stack balance on *all* arms,
// independently of the bounded cursor walk used to rank the successors.
func (p *planner) build(pc uint16, level int) (*block, error) {
	if _, ok := p.Entries[pc]; !ok || !p.permitted(pc) {
		return nil, fmt.Errorf("unavailable public entry")
	}
	b := &block{pc, map[uint16]step{}, map[uint16]map[uint16]bool{}, map[uint16]map[uint16]uint16{}, map[uint16]map[uint16]uint16{}}
	depths := map[uint16]int{}
	var visit func(uint16, int) error
	visit = func(at uint16, depth int) error {
		if d, ok := depths[at]; ok {
			if d != depth {
				return fmt.Errorf("unbalanced join %04x", at)
			}
			return nil
		}
		if len(depths) >= 112 || depth > 4 || depth < 0 {
			return fmt.Errorf("size or stack limit")
		}
		if !p.permitted(at) {
			return fmt.Errorf("hook boundary %04x", at)
		}
		depths[at] = depth
		i := p.Nodes[at]
		if i == nil || i.M != 0 || i.X != 0 || i.NativeReturnTable != nil || i.DispatchReturn != nil || i.DispatchTerminal || (i.DispatchKind != "" || len(i.DispatchEntries) != 0) && !(i.Opcode == 0xfc && i.DispatchKind == "short" && i.DispatchIndexReg == "X") {
			return fmt.Errorf("opaque %04x", at)
		}
		d := p.decode(at, 0)
		if d == nil || i.Opcode != d.Opcode || i.Operand != d.Operand || i.Length != d.Length || i.Mnemonic != d.Mnemonic || i.Mode != d.Mode {
			return fmt.Errorf("decode conflict %04x", at)
		}
		op := i.Mnemonic
		st := step{i, "", at + uint16(i.Length)}
		if at == pc && level != 2 && p.DSP1 && op == "TXY" {
			if code, next := p.projection(at); next != 0 {
				st.code, st.next = code, next
				b.ops[at] = st
				return visit(next, depth)
			}
		}
		switch {
		case i.Opcode == 0x60 || i.Opcode == 0x7c:
			if depth != 0 {
				return fmt.Errorf("unbalanced return %04x", at)
			}
			b.ops[at] = st
			return nil
		case i.Opcode == 0x4c && depth == 0 && level == 0 && p.leaf(uint16(i.Operand)):
			b.ops[at] = st
			return nil
		case i.Opcode == 0x4c || i.Opcode == 0x80 || i.Opcode == 0x82:
			b.ops[at] = st
			return visit(uint16(i.Operand), depth)
		case conditional[op] != "":
			if e := visit(uint16(i.Operand), depth); e != nil {
				return e
			}
		case pushes[op] != "":
			depth++
		case pulls[op] != "":
			depth--
		case i.Opcode == 0xfc:
			// Calls are only admitted with a complete, materializable return
			// suffix. No speculative execution past an opaque child.
			if level != 0 || depth != 1 || !p.pullSuffix(st.next) {
				return fmt.Errorf("opaque call %04x", at)
			}
		case i.Opcode == 0x20:
			if _, ok := p.Entries[uint16(i.Operand)]; !ok || level >= 2 {
				return fmt.Errorf("call missing %04x", i.Operand)
			}
			body, e := p.build(uint16(i.Operand), 2)
			if e != nil {
				return e
			}
			for _, step := range body.ops {
				if step.i.Opcode == 0x7c || step.i.Opcode == 0x20 || step.i.Opcode == 0xfc {
					return fmt.Errorf("open subroutine")
				}
			}
			st.code = inlineCall(body, i)
		case i.Opcode == 0xe2 && i.Operand == 32 && p.DSP1:
			// Byte command followed by a return to wide A.
			ld, store, rep := p.decode(at+2, 1), p.decode(at+4, 1), p.decode(at+7, 1)
			if !p.permitted(at+2) || !p.permitted(at+4) || !p.permitted(at+7) || ld == nil || store == nil || rep == nil || ld.Opcode != 0xa9 || store.Opcode != 0x8d || store.Operand != 0x6000 || rep.Opcode != 0xc2 || rep.Operand != 32 {
				return fmt.Errorf("narrow interval")
			}
			st.next = at + 9
			st.code = fmt.Sprintf("a=(a & 0xff00u)|%du; n=%d; z=%d; p=(uint8)((n<<7)|(v<<6)|(cpu->_flag_I<<2)|(z<<1)|c);cpu_write8(cpu,cpu->DB,0x6000,(uint8)a);", ld.Operand, ld.Operand>>7, 1/(ld.Operand+1))
		default:
			s, ok := Operation(i)
			if !ok {
				return fmt.Errorf("unsupported %04x %s", at, op)
			}
			if p.DSP1 && (i.Mode == cpu65816.ABS && i.Operand == 0x6000 || i.Mode == cpu65816.LONG && i.Operand == 0x7000) {
				s = strings.ReplaceAll(s, "cpu_read16(cpu, ", "sr_sc_port(cpu, ")
			}
			st.code = s
		}
		b.ops[at] = st
		return visit(st.next, depth)
	}
	if err := visit(pc, 0); err != nil {
		if level == 0 {
			if body, term, ok := Nested(p.Program, p.image, pc); ok && term >= pc+2 && p.Nodes[term-2] != nil && p.Nodes[term-2].Opcode == 0xe8 && p.Nodes[term-1] != nil && p.Nodes[term-1].Opcode == 0xe8 {
				b.ops = map[uint16]step{pc: {&instruction{Opcode: 0xea, Mnemonic: foldedAdvance, Address: uint32(p.Bank)<<16 | uint32(pc)}, body, term}, term: {p.Nodes[term], "", term + 3}}
				return b, nil
			}
		}
		if level < 2 {
			if body, term, ok := p.ladder(pc); ok {
				b.ops = map[uint16]step{pc: {&instruction{Opcode: 0xea, Mnemonic: foldedUnknown, Address: uint32(p.Bank)<<16 | uint32(pc)}, body, term}, term: {p.Nodes[term], "", term + 3}}
				return b, nil
			}
			if short, ok := p.shortExit(pc); ok {
				return short, nil
			}
		}
		return nil, err
	}
	return b, nil
}

func (p *planner) pullSuffix(at uint16) bool {
	if i := p.Nodes[at]; i == nil || i.Opcode != 0xfa {
		return false
	}
	for n := 1; n < 10; n++ {
		i := p.Nodes[at+uint16(n)]
		if i == nil {
			return false
		}
		if i.Opcode == 0x7c {
			return true
		}
		if i.Opcode != 0xe8 {
			return false
		}
	}
	return false
}
