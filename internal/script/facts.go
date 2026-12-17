package script

import (
	"fmt"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"strings"
)

// The planning walk is deliberately optimistic. This separate proof starts
// from the exact entry guards emitted by render, never from the walk's guessed
// register values. An open internal edge invalidates the whole entry fact.
// Public handoffs are separate edges: render must check the live cursor
// against this exact domain at the rejoin before using a specialized body.
func (p *planner) inputs() map[uint16]map[uint16]bool {
	body := p.layers[0].blocks
	open := map[uint16]bool{}
	inputs := map[uint16]map[uint16]bool{}
	add := func(dest, x uint16) {
		if inputs[dest] == nil {
			inputs[dest] = map[uint16]bool{}
		}
		inputs[dest][x] = true
	}
	hasHookRoot := false
	for x, h := range p.roots {
		// Manual hook roots can jump straight into callbacks. Automatic
		// hooks always run the public wrapper and rejoin via the guard.
		hasHookRoot = hasHookRoot || !p.Automatic && p.leaf(h)
		add(h, x)
	}
	for h, b := range body {
		if (hasHookRoot && b.callbackOrExit()) || b.shortTail() || p.terminalLeaf(b) {
			open[h] = true
		}
		for at, targets := range b.edges {
			if p.Automatic && b.ops[at].i.Opcode != 0x7c {
				// Indexed calls enter the separate child layer. A direct
				// tail into a hook always goes to the public dispatcher.
				continue
			}
			if b.ops[at].i.Opcode != 0x7c || len(b.cursors[at]) > 16 {
				for dest := range targets {
					open[dest] = true
				}
				continue
			}
			for x, dest := range b.cursors[at] {
				add(dest, x)
			}
		}
	}
	// Do not copy register or branch facts from a public hook. Re-run
	// the real body's proof over the union, and test the exact live X at
	// public reentry. An open internal edge still invalidates that proof.
	for h, xs := range p.rejoins {
		if body[h] != nil {
			for x := range xs {
				add(h, x)
			}
		}
	}
	for h := range open {
		delete(inputs, h)
	}
	return inputs
}

// Use a bounded exact set at the public boundary. The cursor after a
// callback may point into a hole even when the destination is unchanged.
// Keep a lone one-key load open: its local check is no larger and leaves
// a changed cursor on the in-place bus path.
func (p *planner) rejoinProof(b *block, entries map[uint16]bool) map[uint16]map[uint16]bool {
	if len(entries) > 16 {
		return nil
	}
	facts := p.prove(b, entries)
	if len(facts) == 1 {
		for pc := range facts {
			if len(b.loads[pc]) == 1 {
				return nil
			}
		}
	}
	return facts
}

func rejectUnknownCursor(entries map[uint16]bool) string {
	checks := make([]string, 0, len(entries))
	for _, x := range keys(entries) {
		checks = append(checks, fmt.Sprintf("x!=0x%04xu", x))
	}
	return "if(" + strings.Join(checks, "&&") + ")break;"
}

// Enumerate a bounded set of exact (X,Y) pairs. A negative register is
// unknown. At a join, every path must have a known index for a use to fold.
// PLX deliberately kills X even if PHX was visible in the same handler.
type indexPair struct {
	at   uint16
	x, y int
}

func (p *planner) prove(b *block, entries map[uint16]bool) map[uint16]map[uint16]bool {
	if len(entries) == 0 {
		return nil
	}
	todo := make([]indexPair, 0, len(entries))
	for x := range entries {
		todo = append(todo, indexPair{b.head, int(x), -1})
	}
	reached := map[indexPair]bool{}
	out := map[uint16]map[uint16]bool{}
	open := map[uint16]bool{}
	record := func(at uint16, x int) {
		if x < 0 {
			open[at] = true
			return
		}
		if out[at] == nil {
			out[at] = map[uint16]bool{}
		}
		out[at][uint16(x)] = true
	}
	for len(todo) > 0 {
		t := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if reached[t] {
			continue
		}
		if len(reached) > 1024 {
			return nil
		}
		reached[t] = true
		at := t.at
		st, ok := b.ops[at]
		if !ok {
			return nil
		}
		i := st.i
		switch i.Opcode {
		case 0x60:
			continue
		case 0x7c:
			record(at, t.x)
			continue
		case 0x4c, 0x80, 0x82:
			if i.Opcode == 0x4c && p.leaf(uint16(i.Operand)) {
				continue
			}
			t.at = uint16(i.Operand)
			todo = append(todo, t)
			continue
		}
		if conditional[i.Mnemonic] != "" {
			todo = append(todo, indexPair{uint16(i.Operand), t.x, t.y})
		}
		t.at = st.next
		if st.next != at+uint16(i.Length) {
			// A guarded projection ends with TYX and leaves both indices at
			// the starting cursor. All other folded effects are opaque.
			if i.Opcode == 0x9b && p.DSP1 && at == b.head {
				t.y = t.x
			} else {
				t.x, t.y = -1, -1
			}
		} else {
			switch i.Mnemonic {
			case "TXY":
				t.y = t.x
			case "TYX":
				t.x = t.y
			case "INX":
				t.x = inc(t.x, 1)
			case "DEX":
				t.x = inc(t.x, -1)
			case "INY":
				t.y = inc(t.y, 1)
			case "DEY":
				t.y = inc(t.y, -1)
			case "LDX", "LDY", "LDA":
				v := -1
				if i.Mode == cpu65816.IMM {
					v = int(i.Operand)
				}
				if i.Mode == cpu65816.ABSX || i.Mode == cpu65816.ABSY {
					index := t.x
					if i.Mode == cpu65816.ABSY {
						index = t.y
					}
					if index >= 0 {
						v = p.tableWord(index + int(i.Operand))
					}
					// A constant needs the same immutable value under both DB
					// aliases, including when the walk supplied a candidate.
					if candidate, ok := b.loads[at][uint16(index)]; ok && int(candidate) == v {
						record(at, index)
					} else {
						record(at, -1)
					}
				}
				if i.Mnemonic == "LDX" {
					t.x = v
				}
				if i.Mnemonic == "LDY" {
					t.y = v
				}
			case "PLX", "TAX":
				t.x = -1
			case "PLY", "TAY":
				t.y = -1
			case "JSR", "SEP":
				t.x, t.y = -1, -1
			// Whitelist only operations unable to change either index.
			case "TXA", "TYA", "PHA", "PLA", "PHX", "PHY", "STA", "STX", "STY", "STZ", "INC", "DEC", "ASL", "LSR", "ROL", "ROR", "CLC", "SEC", "CLV", "BIT", "TSB", "TRB", "XBA", "AND", "ORA", "EOR", "CMP", "CPX", "CPY", "ADC", "SBC", "NOP":
			default:
				if conditional[i.Mnemonic] == "" {
					t.x, t.y = -1, -1
				}
			}
		}
		todo = append(todo, t)
	}
	for at := range open {
		delete(out, at)
	}
	return out
}

// Use a common result only if every actual live index selects that exact
// record. Require a successful immutable lookup for every element.
func commonWord(indices map[uint16]bool, values map[uint16]uint16) (uint16, bool) {
	var word uint16
	first := true
	for v := range indices {
		value, ok := values[v]
		if !ok || !first && word != value {
			return 0, false
		}
		word = value
		first = false
	}
	return word, !first
}

// Known indices may select several handlers. Collapse adjacent ranges
// with the same destination. No test is needed for holes in this finite
// domain. Retain the public continuation for every uncompiled destination.
func (p *planner) closedJump(i *instruction, indices map[uint16]bool, links map[uint16]uint16, body map[uint16]*block) string {
	if len(indices) == 0 || len(links) > 16 || len(indices) > 16 {
		return ""
	}
	type span struct{ high, dest uint16 }
	var runs []span
	for _, x := range keys(indices) {
		d := p.word(inc(int(x), int(i.Operand)))
		if d < 0x8000 || links[x] != uint16(d) {
			return ""
		}
		dest := uint16(d)
		if len(runs) > 0 && runs[len(runs)-1].dest == dest {
			runs[len(runs)-1].high = x
			continue
		}
		runs = append(runs, span{x, dest})
	}
	var out strings.Builder
	for j, r := range runs {
		if j+1 < len(runs) {
			fmt.Fprintf(&out, "if(x<=0x%04xu)", r.high)
		}
		fmt.Fprintf(&out, "{target=0x%04xu;site=0x%06xu;", r.dest, i.Address)
		if body[r.dest] != nil {
			fmt.Fprintf(&out, "goto h%04x_%04x;}\n", r.dest, r.dest)
		} else {
			out.WriteString("goto slow;}\n")
		}
	}
	return out.String()
}
