package script

import (
	"sort"

	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// A candidate is an existing public wide entry. Neither this census nor
// the rank is an authorization to inline a handler or cross a hook.
const (
	maxScriptHeads   = 16
	maxScriptRecords = 256
)

type headShape struct {
	held, restored, tail, call bool
	fields, steps              map[int]bool
	jumps, branches, size      int
}

// Classify the ways a handler can leave a ROM record. These offsets
// only score evidence. The planner must still prove the cursor effect
// separately and dispatch using the live index.
func scriptShape(nodes map[int]*instruction, head int, public map[int]bool) headShape {
	s := headShape{fields: map[int]bool{}, steps: map[int]bool{}}
	seen := map[int]bool{}
	todo := []int{head}
	for len(todo) != 0 && len(seen) < 96 {
		at := todo[0]
		todo = todo[1:]
		i := nodes[at]
		if i == nil || seen[at] {
			continue
		}
		seen[at] = true
		next := at + int(i.Length)
		switch i.Opcode {
		case 0x00, 0x02, 0x40, 0x60, 0x6b, 0x5c, 0x6c, 0xdc, 0xdb, 0x28, 0xc2, 0xe2:
			continue
		case 0xda, 0x9b: // PHX / TXY near the entry
			s.held = s.held || len(seen) <= 4
		case 0xfa, 0xbb: // PLX / TYX
			s.restored = true
		case 0x20, 0x22, 0xfc:
			s.call = true
		case 0x4c, 0x80, 0x82:
			if i.Opcode == 0x4c && public[int(i.Operand)] {
				s.tail = true
				continue
			}
			todo = append(todo, int(i.Operand))
			continue
		case 0x7c:
			if i.Operand == 0 {
				s.jumps++
				// LDX k,Y / JMP (0,X) reads through a cursor field.
				if load := nodes[at-3]; load != nil && load.Opcode == 0xbe && load.Operand > 0 && load.Operand <= 32 {
					s.fields[int(load.Operand)] = true
				}
				// A restored cursor followed by INX* uses a fixed continuation.
				off := 0
				for off < 16 && nodes[at-1-off] != nil && nodes[at-1-off].Opcode == 0xe8 {
					off++
				}
				if off > 0 {
					s.steps[off] = true
				}
			}
			continue
		}
		if conditional[i.Mnemonic] != "" {
			s.branches++
			todo = append(todo, int(i.Operand))
		}
		todo = append(todo, next)
	}
	s.size = len(seen)
	return s
}

// DiscoverHeads ranks ROM-threaded starts for verified wide JSR (0,X)
// owners. Inspect both byte alignments. A handler can begin at an odd
// address, and an object field can point into a table with an odd stride.
// The result is deliberately open: no entries, obligations or dispatch
// edges are added to the program. Unsupported roots remain opaque.
func (p *Program) DiscoverHeads(image rom.Image, sites []uint16) []uint16 {
	if p == nil || p.Bank&0x40 != 0 || len(sites) == 0 {
		return nil
	}
	q := planner{Program: p, image: image}
	nodes := make(map[int]*instruction, len(p.Nodes))
	public := map[int]bool{}
	for at, i := range p.Nodes {
		if at < 0x8000 || i == nil || i.M != 0 || i.X != 0 {
			continue
		}
		d := q.decode(at, 0)
		if d == nil || i.Address != d.Address || i.Length != d.Length || i.Mnemonic != d.Mnemonic || i.Opcode != d.Opcode || i.Operand != d.Operand || i.Mode != d.Mode {
			continue
		}
		nodes[int(at)] = i
		if _, ok := p.Entries[at]; ok {
			public[int(at)] = true
		}
	}
	records := map[int][]int{}
	refs := map[int]int{}
	for at := 0x8000; at <= 0xfffe; at++ {
		w := q.word(at)
		if w >= 0x8000 {
			refs[w]++
			if public[w] {
				records[w] = append(records[w], at)
			}
		}
	}
	// A literal cursor or a contiguous table feeding an owner's LDX has
	// stronger provenance than a cluster of words found elsewhere.
	direct := map[int]bool{}
	biases := map[int]bool{}
	seen := map[uint16]bool{}
	for _, pc := range sites {
		at := int(pc)
		i := nodes[at]
		if i == nil || i.Opcode != 0xfc || i.Operand != 0 {
			return nil
		}
		if seen[pc] {
			continue
		}
		seen[pc] = true
		// The decoder's report-only candidate extension is deliberately
		// excluded, including when a raw ROM word would match it.
		for _, addr := range i.DispatchEntries {
			if addr>>16 == uint32(p.Bank) {
				direct[int(uint16(addr))] = true
			}
		}
		bias := 0
		for j := 0; j < 8; j++ {
			prev := nodes[at-1]
			if prev == nil {
				break
			}
			if prev.Opcode == 0xe8 {
				bias++
			} else if prev.Opcode != 0xda && prev.Opcode != 0x5a && prev.Opcode != 0x48 && prev.Opcode != 0xea {
				break
			}
			at--
		}
		if load := nodes[at-3]; load != nil {
			switch load.Opcode {
			case 0xa2:
				direct[q.word(int(load.Operand)+bias)] = true
			case 0xbe:
				for j := 0; j < 32; j++ {
					entry := q.word(int(load.Operand) + 2*j)
					h := q.word(entry + bias)
					if !public[h] {
						break
					}
					direct[h] = true
				}
			}
		}
		if load := nodes[at-2]; load != nil && load.Opcode == 0xb6 && bias > 0 {
			biases[bias] = true
		}
	}
	// Ranks reflect sources of evidence, never runtime frequencies.
	// A record run with a header is useful when an owner fetches a
	// pointer from a field and advances it before calling. Give less
	// weight to that evidence than to a verified lookup through the
	// record itself. Prefer shared continuations over isolated matches.
	type choice struct{ head, grade, links int }
	var ranked []choice
	for h, positions := range records {
		if len(positions) > maxScriptRecords {
			continue
		}
		s := scriptShape(nodes, h, public)
		selectors, continuations, links, prefixes := 0, 0, 0, 0
		for _, pos := range positions {
			for off := range s.fields {
				if public[q.word(q.word(pos+off))] {
					selectors++
				}
			}
			for off := range s.steps {
				if public[q.word(pos+off)] {
					continuations++
				}
			}
			links += refs[pos]
			// A skipped prefix is evidence if it is zero or itself
			// referenced as a record base. A preceding handler word
			// generally means this is an interior continuation.
			for bias := range biases {
				if tag := q.word(pos - bias); tag >= 0 && !public[tag] && (tag == 0 || refs[pos-bias] > 0) {
					prefixes++
					break
				}
			}
		}
		grade := 0
		switch {
		case direct[h]:
			grade = 5
		case s.held && selectors >= 2 && s.branches > 0,
			s.held && s.restored && s.tail && s.jumps == 0 && links >= 2,
			s.held && s.restored && s.call && s.branches > 0 && continuations >= 2 && s.size <= 16:
			grade = 4
		case s.held && s.branches > 0 && prefixes >= 2 && continuations >= 2:
			grade = 3
		case s.held && (selectors > 0 || continuations > 0) && (prefixes > 0 || links > 0):
			grade = 2
		case s.held && s.call && s.restored && continuations > 0:
			grade = 1
		default:
			continue
		}
		ranked = append(ranked, choice{h, grade, selectors + continuations + min(links, 8) + prefixes})
	}
	sort.Slice(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if a.grade != b.grade {
			return a.grade > b.grade
		}
		if a.links != b.links {
			return a.links > b.links
		}
		return a.head < b.head
	})
	var heads []uint16
	remaining := maxScriptRecords
	for _, c := range ranked {
		if len(heads) >= maxScriptHeads {
			break
		}
		if len(records[c.head]) <= remaining {
			heads = append(heads, uint16(c.head))
			remaining -= len(records[c.head])
		}
	}
	return heads
}
