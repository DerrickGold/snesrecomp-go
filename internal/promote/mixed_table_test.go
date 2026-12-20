package promote

import (
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestMixedTableEligibility(t *testing.T) {
	key := ir.HandlerKey{Address: 0x018120}
	open := &routine{Unit: &Unit{Key: key}, open: true, done: true}
	caller := &routine{Unit: &Unit{Key: ir.HandlerKey{Address: 0x018000}}}
	closed := &routine{Unit: &Unit{Key: ir.HandlerKey{Address: 0x018100}}}
	program := Program{routines: map[ir.HandlerKey]*routine{key: open}, canonical: func(b byte) byte { return b }}
	block := Block{PC: 0x018040, Table: &Table{Divisor: 2, Entries: make([]uint32, 16)}}
	site := call{op: &ir.Call{}, targets: make([]*routine, 16)}
	site.targets[0], site.targets[2] = closed, closed
	block.Table.Entries[0], block.Table.Entries[2] = closed.Key.Address, closed.Key.Address
	for j := 3; j < 16; j++ {
		block.Table.Entries[j] = key.Address
	}
	site.target = program.tableOpen(caller, &block, &site)
	if site.target != open {
		t.Fatal("did not select the repeated open target")
	}
	targets, choices := site.compactTable(block.Table)
	if len(targets) != 1 || targets[0] != closed || !slices.Equal(choices[:4], []uint8{0, 255, 0, 254}) {
		t.Fatalf("unexpected selector layout %v", choices)
	}
	reject := func(reason string) {
		t.Helper()
		if program.tableOpen(caller, &block, &site) != nil {
			t.Fatal(reason)
		}
	}
	open.Hooked = true
	reject("bypassed an entry hook")
	open.Hooked = false
	open.done = false
	reject("accepted a recursive edge before analysis finished")
	open.done = true
	open.low = maxStack
	reject("accepted an unbounded stack requirement")
	open.low = 0
	block.Banked = true
	reject("changed a banked return")
	block.Banked = false
	site.op.Long = true
	reject("changed a long call")
	site.op.Long = false
	block.Table.Long = true
	reject("accepted a table that sets the bank")
	block.Table.Long = false
	block.PC = 0x028040
	reject("changed PB")
	block.PC = 0x018040
	block.X = 1
	reject("entered at the wrong X width")
	block.X = 0
	for i := 3; i < 8; i++ {
		block.Table.Entries[i] = 0
	}
	reject("accepted a tied or absent destination")
}
