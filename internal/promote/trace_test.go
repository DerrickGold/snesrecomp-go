package promote

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// A chain of first blocks that call on is no cycle. The last routine sets the
// widths, so every caller before it may ignore them, however long the chain.
func TestIgnoresFollowsAChainOfImmediateCalls(t *testing.T) {
	for _, length := range []int{2, 3, 6} {
		p := &Program{routines: map[ir.HandlerKey]*routine{}}
		for i := 0; i < length; i++ {
			address, dest := uint32(0x8000+i*8), uint32(0x8000+(i+1)*8)
			key := ir.HandlerKey{Address: address}
			b := Block{PC: address, Code: []Instr{{PC: address, Ops: []ir.Op{ir.Call{SourcePC: &address, Target: &dest}}}}}
			if i == length-1 {
				b = Block{PC: address, Code: []Instr{{PC: address, Sets: 3}}}
			}
			p.routines[key] = &routine{Unit: &Unit{Key: key, Blocks: []Block{b}}}
		}
		tr := tracer{Program: p}
		first := p.routines[ir.HandlerKey{Address: 0x8000}]
		if !tr.ignores(first, 0, 3, 12) || !tr.ignores(first, 0, 3, 1) {
			t.Errorf("lost the proof through %d immediate calls", length)
		}
		// One that needs a width first proves nothing for any of them.
		last := p.routines[ir.HandlerKey{Address: uint32(0x8000 + (length-1)*8)}]
		last.Blocks[0].Code[0].Needs = 1
		if tr.ignores(first, 0, 3, 12) {
			t.Errorf("ignored a width the end of %d calls depends on", length)
		}
	}
}

// A cycle through ordinary successors still ends by its budget, and a call
// cycle entered from a longer path ends as well.
func TestIgnoresEndsOnEveryCycle(t *testing.T) {
	loop := &routine{Unit: &Unit{Blocks: []Block{
		{Code: []Instr{{}}, Next: []Edge{{Target: 1}}},
		{Code: []Instr{{}}, Next: []Edge{{Target: 0}}},
	}}}
	tr := tracer{Program: &Program{routines: map[ir.HandlerKey]*routine{}}}
	if tr.ignores(loop, 0, 3, 12) {
		t.Error("a loop that never sets the widths ignores them")
	}
	self := uint32(0x9000)
	key := ir.HandlerKey{Address: self}
	recursive := &routine{Unit: &Unit{Key: key, Blocks: []Block{
		{PC: self, Code: []Instr{{}}, Next: []Edge{{Target: 1}}},
		{PC: self + 2, Code: []Instr{{PC: self + 2, Ops: []ir.Op{ir.Call{SourcePC: &self, Target: &self}}}}},
	}}}
	tr = tracer{Program: &Program{routines: map[ir.HandlerKey]*routine{key: recursive}}}
	if tr.ignores(recursive, 0, 3, 12) {
		t.Error("a routine that only calls itself ignores the widths")
	}
}
