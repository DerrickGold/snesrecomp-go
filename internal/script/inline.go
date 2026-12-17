package script

import (
	"fmt"
	"slices"
	"strings"
)

// A family of cursor values can share one indexed subroutine even if the
// public call is open. A failed guard enters the ordinary child exactly
// once. Once inside, carry registers and mirrored flags straight through
// an RTS. A live tail transfer must instead resume the *target* with the
// original child's activation and the actual transfer site.
func (p *planner) inlineChild(b *block, at uint16) string {
	// Select by static fan-in, with no replay probabilities. Keep the
	// real target guard even for a single surviving edge.
	var head uint16
	counts := map[uint16]int{}
	for _, dest := range b.cursors[at] {
		counts[dest]++
	}
	for dest, n := range counts {
		if n*2 > len(b.cursors[at]) {
			head = dest
		}
	}
	if head == 0 {
		return ""
	}
	child := p.layers[1].blocks[head]
	if child == nil || len(child.ops) > 48 {
		return ""
	}
	returns := false
	for _, st := range child.ops {
		switch st.i.Opcode {
		case 0x60:
			returns = true
		case 0xfc, 0xea, 0x20, 0xe2:
			return ""
		}
		if st.next != uint16(st.i.Address)+uint16(st.i.Length) {
			return ""
		}
	}
	if !returns {
		return ""
	}
	var s strings.Builder
	prefix := fmt.Sprintf("child%04x_%04x_", b.head, at)
	fallback := prefix + "resume"
	guard := strings.ReplaceAll(child.fieldGuards(), "goto slow;", "goto "+fallback+";")
	fmt.Fprintf(&s, "if(child==0x%04xu){\n%s goto %s%04x;\n", head, guard, prefix, head)
	for _, pc := range keys(child.ops) {
		st := child.ops[pc]
		fmt.Fprintf(&s, "%s%04x:;\n", prefix, pc)
		switch st.i.Opcode {
		case 0x60:
			fmt.Fprintf(&s, "cpu_trace_block(cpu,0x%06xu);sp+=2;goto h%04x_%04x;\n", st.i.Address, b.head, b.ops[at].next)
		case 0x7c:
			fmt.Fprintf(&s, "child_site=0x%06xu;\n", st.i.Address)
			if len(child.cursors[pc]) <= 16 {
				for _, x := range keys(child.cursors[pc]) {
					fmt.Fprintf(&s, "if(x==0x%04xu){child=0x%04xu;goto %s;}\n", x, child.cursors[pc][x], fallback)
				}
			}
			fmt.Fprintf(&s, "child=cpu_read16_bank_wrap(cpu,cpu->PB,(uint16)(x+%du));goto %s;\n", st.i.Operand, fallback)
		default:
			fmt.Fprintln(&s, simple(st, prefix))
		}
	}
	fmt.Fprintf(&s, "}\n%s:;\n", fallback)
	return s.String()
}

// Hash candidates from a bounded family. Always compare the full live
// cursor before relying on the associated payload. Cursor zero is reserved
// as the empty marker. A failed search leaves the ordinary path in place.
type cursorTable struct {
	slots      []uint16
	multiplier uint32
	shift      uint
}

func sparseKeys(in []uint16) (cursorTable, bool) {
	if len(in) < 5 || len(in) > 160 || in[0] == 0 {
		return cursorTable{}, false
	}
	slots := [1024]uint16{}
	for shift := uint(28); shift >= 22; shift-- {
		n := 1 << (32 - shift)
		if n*2 < len(in)*3 {
			continue
		}
		if n > len(in)*12 {
			break
		}
		// For a large selector spend a bounded amount of generator
		// time before doubling its footprint. The generated lookup stays
		// one multiply, shift and full-key comparison on every target.
		limit := uint32(2048)
		if len(in) >= 32 && n >= 128 {
			limit = 1 << 18
		}
		for seed := uint32(1); seed <= limit; seed++ {
			mult := seed * 2654435769
			clear(slots[:n])
			ok := true
			for _, x := range in {
				k := (uint32(x) * mult) >> shift
				if slots[k] != 0 {
					ok = false
					break
				}
				slots[k] = x
			}
			if ok {
				return cursorTable{slots[:n], mult, shift}, true
			}
		}
	}
	return cursorTable{}, false
}

// Leave short and dense sets to the C compiler. For scattered sites, bound
// the table to four words per input and verify the full call address. A
// hash collision, empty slot or bank alias must fail before admission.
func (p *planner) emitSiteGuard(s *strings.Builder) {
	if len(p.Sites) >= 12 {
		first := slices.Min(p.Sites)
		if first != 0 && int(slices.Max(p.Sites)-first) >= 2*len(p.Sites) {
			if t, ok := sparseKeys(p.Sites); ok && len(t.slots) <= 4*len(p.Sites) {
				fmt.Fprintf(s, "static const uint32 sites[%d]={\n", len(t.slots))
				for idx, pc := range t.slots {
					if pc != 0 {
						fmt.Fprintf(s, "[%d]=0x%02x%04xu,\n", idx, p.Bank, pc)
					}
				}
				fmt.Fprintf(s, "};\nif(!jsr || sites[((uint32)(uint16)jsr*%du)>>%d]!=jsr)return -2;\n", t.multiplier, t.shift)
				return
			}
		}
	}
	s.WriteString("switch(jsr){")
	for _, site := range p.Sites {
		fmt.Fprintf(s, "case 0x%02x%04xu:", p.Bank, site)
	}
	s.WriteString("break;default:return -2;}\n")
}

func (p *planner) selectRoot(shared map[uint16]uint16) (string, map[uint16]uint16) {
	ids := map[uint16]uint16{}
	pcs := keys(p.roots)
	if len(pcs) < 12 {
		return "", nil
	}
	t, ok := sparseKeys(pcs)
	if !ok {
		return "", nil
	}
	for _, x := range pcs {
		dest := p.roots[x]
		if ids[dest] == 0 {
			// The top bit distinguishes a public wrapper from a small
			// compiled handler ordinal. Both forms retain the full cursor.
			if p.Automatic && dest >= 0x8000 && p.leaf(dest) {
				ids[dest] = dest
			} else if shared != nil {
				if shared[dest] == 0 {
					return "", nil
				}
				ids[dest] = shared[dest]
			} else {
				ids[dest] = uint16(len(ids) + 1)
			}
		}
	}
	var s strings.Builder
	fmt.Fprintf(&s, "static const uint32 roots[%d]={\n", len(t.slots))
	for k, x := range t.slots {
		if x != 0 {
			fmt.Fprintf(&s, "[%d]=0x%04x%04xu,\n", k, ids[p.roots[x]], x)
		}
	}
	fmt.Fprintf(&s, "};\nconst uint32 tag=roots[((uint32)cpu->X*%du)>>%d];\nif(!tag || (uint16)tag!=cpu->X)return -2;\nuint16 target;\n", t.multiplier, t.shift)
	return s.String(), ids
}

// build has already proved PLX, zero or more INX, then JMP (base,X).
func (b *block) callSuffix(at uint16) uint16 {
	pc := at + 4
	for b.ops[pc].i.Opcode == 0xe8 {
		pc++
	}
	return pc
}

type fusedCall struct {
	table, child, tail string
}

// Fuse LDY abs,X; TYX; JSR (base,X) when the two loads point into
// immutable windows. No entry or branch may bypass the first instruction.
// On a miss LDY still observes memory before JSR pushes its return address.
func (p *planner) fuseCall(b *block, at uint16) *fusedCall {
	st := b.ops[at]
	if st.i == nil || st.i.Opcode != 0xfc || at < 4 || len(b.loads[at-4]) < 5 || b.head == at || b.head == at-1 {
		return nil
	}
	ld, move := b.ops[at-4], b.ops[at-1]
	if ld.i == nil || move.i == nil || ld.i.Opcode != 0xbc || move.i.Opcode != 0xbb || ld.next != at-1 || move.next != at {
		return nil
	}
	for pc, s := range b.ops {
		if s.next == at && pc != at-1 || s.next == at-1 && pc != at-4 {
			return nil
		}
		if conditional[s.i.Mnemonic] != "" || s.i.Opcode == 0x4c || s.i.Opcode == 0x80 || s.i.Opcode == 0x82 {
			dest := uint16(s.i.Operand)
			if dest == at || dest == at-1 {
				return nil
			}
		}
	}
	type pair struct{ cursor, target uint16 }
	vals := map[uint16]pair{}
	for x, y := range b.loads[at-4] {
		if p.tableWord(int(x)+int(ld.i.Operand)) != int(y) {
			continue
		}
		target := p.word(inc(int(y), int(st.i.Operand)))
		if target >= 0x8000 {
			vals[x] = pair{y, uint16(target)}
		}
	}
	t, ok := sparseKeys(keys(vals))
	if !ok {
		return nil
	}
	// For large fanouts the suffix otherwise always reads the bus. Only
	// share the immutable PB word when the exact post-INX cursor agrees.
	// Neither the caller's saved X nor the child is trusted to preserve it.
	end := b.callSuffix(at)
	advance := end - at - 4
	tails := map[uint16]uint16{}
	if links := b.cursors[end]; len(links) > 16 {
		base := int(b.ops[end].i.Operand)
		for from := range vals {
			x := from + advance
			if dest := links[x]; dest >= 0x8000 && p.word(inc(int(x), base)) == int(dest) {
				tails[from] = dest
			}
		}
	}
	shared := len(tails) >= 5
	name, extra := "sc_calls", ""
	if shared {
		// The two instructions need a single table in the enclosing
		// function, with a separate name for each handler and call.
		name, extra = fmt.Sprintf("h%04x_%04x_sc_calls", b.head, at), ",tail"
	}
	var s strings.Builder
	fmt.Fprintf(&s, "static const struct{uint16 from,cursor,handler%s;} %s[%d]={\n", extra, name, len(t.slots))
	for k, x := range t.slots {
		if x != 0 {
			v := vals[x]
			fmt.Fprintf(&s, "[%d]={0x%04xu,0x%04xu,0x%04xu", k, x, v.cursor, v.target)
			if shared {
				fmt.Fprintf(&s, ",0x%04xu", tails[x])
			}
			s.WriteString("},\n")
		}
	}
	s.WriteString("};\n")
	f := &fusedCall{}
	row := name + "[sc_ix]"
	if shared {
		f.table = s.String()
		s.Reset()
		// Rehash the real restored cursor, even when the child changed the
		// stacked word to another valid key. A hole, collision or missing
		// PB word still performs the original bank-wrapped read.
		f.tail = fmt.Sprintf("const uint16 sc_from=(uint16)(x-%du); const unsigned sc_ix=((uint32)sc_from*%du)>>%d;\nif(sc_from && %s.from==sc_from && %s.tail)target=%s.tail;else ",
			advance, t.multiplier, t.shift, row, row, row)
	}
	fmt.Fprintf(&s, "const unsigned sc_ix=((uint32)x*%du)>>%d;\nif(x && %s.from==x){ x=y=%s.cursor; child=%s.handler; n=x>>15; z=!x; p=(uint8)((p&~0x82u)|(n<<7)|(z<<1)); } else { %s %s child=0; }\n", t.multiplier, t.shift, row, row, row, ld.code, move.code)
	f.child = s.String()
	return f
}

// WithBindings puts the exact hook pairs in the same translation unit as
// the script owner. A small program may not have emitted a route table.
func WithBindings(header, definitions string) string {
	if definitions == "" || !strings.Contains(header, "sr_script_bindings") {
		return header
	}
	return runtimeHeader + "#if SR_SCRIPT_FAST\n" + definitions + "#endif\n" + strings.TrimPrefix(header, runtimeHeader)
}

// Bind the same verified destinations to their wide registry rows. An
// opaque wrapper still runs normally. On its way out the runtime can use
// a single full-PC check for both lookup and the generated rejoin index.
// A missing row, a small program or a poor hash retains the usual selector.
func (p *planner) registryRoutes(labels map[uint16]uint16) (string, *RouteTable) {
	if !p.Automatic || len(labels) == 0 || len(p.WideRows) == 0 {
		return "", nil
	}
	known := make(map[uint16]bool)
	for pc := range labels {
		if _, ok := p.WideRows[pc]; !ok {
			return "", nil
		}
		known[pc] = true
	}
	for pc := range p.publicBindings() {
		if _, ok := p.WideRows[pc]; ok {
			known[pc] = true
		}
	}
	t, ok := sparseKeys(keys(known))
	if !ok {
		return "", nil
	}
	var s strings.Builder
	var count uint32
	fmt.Fprintf(&s, "static const SrScriptRoute slots[%d]={\n", len(t.slots))
	for k, pc := range t.slots {
		if pc != 0 {
			count = max(count, p.WideRows[pc]>>24)
			fmt.Fprintf(&s, "[%d]={0x%02x%02x%04xu,%du},\n", k, labels[pc], p.Bank, pc, p.WideRows[pc])
		}
	}
	s.WriteString("};\n")
	bindings := "NULL"
	if count != 0 {
		bindings = "sr_script_bindings"
	}
	fmt.Fprintf(&s, "static const SrScriptRoutes routes={slots,%du,%du,%s,%du,true};\n", t.multiplier, t.shift, bindings, count)
	// Describe only the final checked table. A candidate that could not
	// be represented by the sparse layout has no routed dependency.
	hints := &RouteTable{Slots: len(t.slots), Readers: []string{"sr_script_resume_routed", "sr_script_child_routed"}}
	for _, pc := range keys(known) {
		addr := uint32(p.Bank)<<16 | uint32(pc)
		hints.Destinations = append(hints.Destinations, addr)
		if labels[pc] != 0 {
			hints.Continuations = append(hints.Continuations, addr)
		}
		if p.WideRows[pc]>>24 != 0 {
			hints.Public = append(hints.Public, addr)
		}
	}
	return s.String(), hints
}

const minRejoinHeads = 12

// Map a sparse set of live public addresses to compact ordinals. Validate
// the entire target before reloading register state. Unseen addresses,
// including hash collisions and mapper aliases, resume the public path.
func (p *planner) rejoinSelector(s *strings.Builder, heads []uint16) map[uint16]uint16 {
	if len(heads) >= minRejoinHeads {
		if t, ok := sparseKeys(heads); ok {
			ids := map[uint16]uint16{}
			for i, h := range heads {
				ids[h] = uint16(i + 1)
			}
			fmt.Fprintf(s, "static const uint32 transfers[%d]={\n", len(t.slots))
			for idx, h := range t.slots {
				if h != 0 {
					fmt.Fprintf(s, "[%d]=0x%02x%02x%04xu,\n", idx, ids[h], p.Bank, h)
				}
			}
			fmt.Fprintf(s, "};\nuint32 transfer=transfers[((uint32)target*%du)>>%d];\n", t.multiplier, t.shift)
			s.WriteString("if(!transfer || (transfer&0xffffffu)!=dest)return sr_script_resume(cpu,dest,next,entry_s,jsr);\n")
			return ids
		}
	}
	return nil
}
