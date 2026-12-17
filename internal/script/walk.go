package script

import (
	"fmt"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// Cursor facts only select successors for direct links. All predictions,
// including a register restored by PLX, are checked against the live target.
type cursor struct {
	pc      uint16
	x, y, a int
	stack   [4]int
	depth   int
}
type work struct {
	pos   uint16
	level int
	head  uint16
}

func inc(r int, delta int) int {
	if r < 0 {
		return -1
	}
	return (r + delta) & 65535
}

func (p *planner) trace(b *block, x uint16, level int, enqueue func(work)) {
	todo := []cursor{{pc: b.head, x: int(x), y: -1, a: -1}}
	seen := map[cursor]bool{}
	for len(todo) > 0 && len(seen) < 512 {
		t := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[t] {
			continue
		}
		seen[t] = true
		st, ok := b.ops[t.pc]
		if !ok {
			continue
		}
		i := st.i
		op := i.Mnemonic
		arg := int(i.Operand)
		at := t.pc
		t.pc = st.next
		if i.Opcode == 0x60 {
			continue
		}
		if conditional[op] != "" {
			u := t
			u.pc = uint16(arg)
			todo = append(todo, u)
		}
		if i.Opcode == 0x4c && level == 0 && p.leaf(uint16(i.Operand)) {
			if t.x >= 0 {
				pos := inc(t.x, 2)
				if next := p.word(pos); next >= 0x8000 {
					if b.edges[at] == nil {
						b.edges[at] = map[uint16]bool{}
					}
					b.edges[at][uint16(next)] = true
					enqueue(work{uint16(pos), level, uint16(next)})
				}
			}
			continue
		}
		if op == foldedUnknown {
			t.x = -1
			t.y = -1
			t.a = -1
		}
		if op == foldedAdvance && st.code != "" {
			t.x = inc(t.x, 2)
			t.y = -1
			t.a = -1
		}
		if i.Opcode == 0x80 || i.Opcode == 0x82 || i.Opcode == 0x4c {
			t.pc = uint16(arg)
		}
		if i.Opcode == 0x7c || i.Opcode == 0xfc {
			call := i.Opcode == 0xfc
			if call && t.x < 0 && i.DispatchKind == "short" {
				for _, dest := range i.DispatchEntries {
					if byte(dest>>16) == p.Bank && uint16(dest) >= 0x8000 {
						enqueue(work{0, 1, uint16(dest)})
					}
				}
			}
			if t.x >= 0 {
				next := p.word(inc(t.x, arg))
				if next >= 0x8000 {
					n := uint16(next)
					if b.cursors[at] == nil {
						b.cursors[at] = map[uint16]uint16{}
					}
					b.cursors[at][uint16(t.x)] = n
					if b.edges[at] == nil {
						b.edges[at] = map[uint16]bool{}
					}
					b.edges[at][n] = true
					child := level
					if call {
						child++
					}
					enqueue(work{uint16(t.x), child, n})
				}
			}
			if !call {
				continue
			}
			t.x, t.y, t.a = -1, -1, -1
		}
		if pushes[op] != "" {
			t.stack[t.depth] = map[string]int{"PHX": t.x, "PHY": t.y, "PHA": t.a}[op]
			t.depth++
		}
		if pulls[op] != "" {
			t.depth--
		}
		load := -1
		switch i.Mode {
		case cpu65816.IMM:
			load = arg
		case cpu65816.ABSX:
			if t.x >= 0 {
				load = p.tableWord(t.x + arg)
			}
		case cpu65816.ABSY:
			if t.y >= 0 {
				load = p.tableWord(t.y + arg)
			}
		}
		if load >= 0 && (i.Mode == cpu65816.ABSX || i.Mode == cpu65816.ABSY) && (op == "LDX" || op == "LDY" || op == "LDA") {
			idx := t.x
			if i.Mode == cpu65816.ABSY {
				idx = t.y
			}
			if b.loads[at] == nil {
				b.loads[at] = map[uint16]uint16{}
			}
			b.loads[at][uint16(idx)] = uint16(load)
		}
		switch op {
		case "TYX":
			t.x = t.y
		case "TXY":
			t.y = t.x
		case "TAX":
			t.x = t.a
		case "TAY":
			t.y = t.a
		case "TXA":
			t.a = t.x
		case "TYA":
			t.a = t.y
		case "PLX":
			t.x = t.stack[t.depth]
		case "PLY":
			t.y = t.stack[t.depth]
		case "PLA":
			t.a = t.stack[t.depth]
		case "INX":
			t.x = inc(t.x, 1)
		case "INY":
			t.y = inc(t.y, 1)
		case "DEX":
			t.x = inc(t.x, -1)
		case "DEY":
			t.y = inc(t.y, -1)
		case "LDX":
			t.x = load
		case "LDY":
			t.y = load
		case "LDA":
			t.a = load
		case "ADC", "SBC", "XBA", "AND", "ORA", "EOR", "ROR", "ROL", "LSR", "ASL", "INC", "DEC":
			t.a = -1
		case "JSR":
			t.a, t.x, t.y = -1, -1, -1
		}
		todo = append(todo, t)
	}
}

// A public continuation can follow an opaque handoff. Look backwards
// from each verified record to find other instances of a call wrapper
// immediately preceding it. These are candidates only: the child's entry,
// restored cursor and next transfer are checked at their respective uses.
func (p *planner) linkPredecessors(b *block, enqueue func(work)) {
	for _, pc := range keys(b.ops) {
		if b.ops[pc].i.Opcode != 0xfc {
			continue
		}
		end := pc + 4
		for b.ops[end].i.Opcode == 0xe8 {
			end++
		}
		offset := int(end-pc-4) + int(b.ops[end].i.Operand)
		for _, pos := range keys(p.roots) {
			before := int(pos) - offset
			if before >= 0x8000 && p.word(before) == int(b.head) {
				enqueue(work{uint16(before), 0, b.head})
			}
		}
	}
}
func (p *Program) plan(image rom.Image, cfg Config) (*planner, error) {
	if p.Bank&0x7f >= 0x40 || len(cfg.Heads) == 0 || len(cfg.Sites) == 0 {
		return nil, fmt.Errorf("expected bank with WRAM mirrors, heads and call sites")
	}
	pl := &planner{Program: p, image: image, Config: cfg, roots: map[uint16]uint16{}, failures: map[uint16]string{}}
	for j := range pl.layers {
		pl.layers[j] = layer{blocks: map[uint16]*block{}}
	}
	for _, pc := range cfg.Sites {
		d := pl.decode(pc, 0)
		if i := p.Nodes[pc]; i == nil || i.Opcode != 0xfc || i.Operand != 0 || d == nil || d.Opcode != 0xfc || d.Operand != 0 || i.Length != d.Length || i.M != 0 || i.X != 0 {
			return nil, fmt.Errorf("site %04x is not a decoded JSR (0,X)", pc)
		}
	}
	heads := map[uint16]bool{}
	for _, pc := range cfg.Heads {
		heads[pc] = true
	}
	seen := map[work]bool{}
	var todo []work
	enqueue := func(w work) {
		if !seen[w] && len(seen) < 4096 {
			seen[w] = true
			todo = append(todo, w)
		}
	}
	for x := 0x8000; x <= 0xfffe; x++ {
		v := pl.word(x)
		if v < 0x8000 || !heads[uint16(v)] {
			continue
		}
		pl.roots[uint16(x)] = uint16(v)
		enqueue(work{uint16(x), 0, uint16(v)})
	}
	hints := pl.candidateWalker()
	opaque := map[uint16]*block{}
	if hints != nil {
		pl.rejoins = make(map[uint16]map[uint16]bool)
	}
	for len(todo) > 0 {
		w := todo[0]
		todo = todo[1:]
		a := pl.layers[w.level]
		pc := w.head
		b, ok := a.blocks[pc]
		if !ok {
			var err error
			b, err = pl.build(pc, w.level)
			if err != nil {
				pl.failures[pc] = err.Error()
			}
			a.blocks[pc] = b
			if b != nil && w.level == 0 {
				pl.linkPredecessors(b, enqueue)
			}
		}
		if b == nil {
			if hints != nil && w.level == 0 && pl.leaf(pc) {
				hint, seen := opaque[pc]
				if !seen {
					hint, _ = hints.build(pc, 0)
					opaque[pc] = hint
				}
				if hint != nil {
					hints.trace(hint, w.pos, 0, func(next work) {
						if next.level == 0 {
							// A handler reached by both guest code and an
							// opaque tail may have a different X in each.
							// This is a candidate, even when already queued.
							if next.pos >= 0x8000 && pl.word(int(next.pos)) == int(next.head) {
								entries := pl.rejoins[next.head]
								if entries == nil {
									entries = map[uint16]bool{}
									pl.rejoins[next.head] = entries
								}
								if len(entries) < 16 {
									entries[next.pos] = true
								}
							}
							enqueue(next)
						}
					})
				}
			}
			continue
		}
		pl.trace(b, w.pos, w.level, enqueue)
	}
	for _, a := range pl.layers {
		for pc, b := range a.blocks {
			if b == nil {
				delete(a.blocks, pc)
			}
		}
	}
	for x, h := range pl.roots {
		if pl.layers[0].blocks[h] == nil && !pl.leaf(h) {
			delete(pl.roots, x)
		}
	}
	if len(pl.roots) == 0 && !cfg.Automatic {
		return nil, fmt.Errorf("no admitted script roots (%v)", pl.failures)
	}
	return pl, nil
}

func (p *Program) Generate(image rom.Image, cfg Config) (string, error) {
	a, e := p.plan(image, cfg)
	if e != nil {
		return "", e
	}
	return a.render(), nil
}

// The original guest behind a conditional public wrapper is useful only
// as a source of possible continuation addresses. It is never executable
// in the automatic plan. Do not copy any load, edge or register fact
// from this walk. Every candidate goes through the real planner again
// and a handoff requires the exact live public destination.
func (p *planner) candidateWalker() *planner {
	if !p.Automatic {
		return nil
	}
	guest := New(p.Bank)
	guest.Nodes = p.Nodes
	hooks := false
	for pc, obligations := range p.Entries {
		if p.leaf(pc) {
			guest.Entries[pc] = nil
			hooks = true
		} else {
			guest.Entries[pc] = obligations
		}
	}
	if !hooks {
		return nil
	}
	return &planner{Program: guest, image: p.image, Config: Config{Automatic: true, DSP1: p.DSP1}}
}
