// Package script specializes groups of ROM threaded handlers. Public entries
// and all slow edges remain available to both native and packed callers.
package script

import (
	"reflect"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
)

type Program struct {
	// Optional post-pruning wide registry rows. Only the live runtime
	// table can confirm a hint. A row never supplies new graph edges.
	WideRows map[uint16]uint32
	Bank     byte
	Entries  map[uint16][]string
	Nodes    map[uint16]*cpu65816.Instruction
}

func New(bank byte) *Program {
	return &Program{Bank: bank, Entries: make(map[uint16][]string), Nodes: make(map[uint16]*cpu65816.Instruction)}
}

// Use post-pruning instruction boundaries. A conflicting decode, width or
// pseudo-op is never a basis for replacing a transfer.
func (p *Program) Add(pc uint16, g *decoder.Graph, obligations []string) {
	if g == nil || g.Entry.M != 0 || g.Entry.X != 0 || g.Entry.PC != uint32(p.Bank)<<16|uint32(pc) {
		return
	}
	p.Entries[pc] = obligations
	for k, d := range g.Instructions {
		if d == nil || d.Instruction == nil || byte(k.PC>>16) != p.Bank || k.X != 0 || k.M != 0 {
			continue
		}
		i := *d.Instruction
		i.M = k.M
		i.X = k.X
		a := uint16(k.PC)
		if old, ok := p.Nodes[a]; ok && (old == nil || !reflect.DeepEqual(old, &i)) {
			p.Nodes[a] = nil
			continue
		}
		p.Nodes[a] = &i
	}
}
