package regions

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestLongStoreWindowIncludesBankOffset(t *testing.T) {
	for _, b := range []byte{0x7e, 0x7f} {
		for _, off := range []uint32{0, 0x1fff, 0xfffe, 0xffff} {
			x := ir.X
			op := ir.Write{Seg: ir.SegRef{Kind: ir.Long, Bank: &b, Offset: off, Index: &x}, Width: 2}
			p := &StatePlan{Memory: &MemoryPlan{}, Traversal: &TraversalPlan{}, Blocks: []StateNode{{Body: [][]ir.Op{{op}}}}}
			miss := p.memoryWindows(map[ir.Reg]memoryBound{x: {entry: x}}, []indexFacts{{}}, &LoopCheck{})
			if b == 0x7f && off == 0xffff {
				if miss != "wram-range" {
					t.Fatalf("overflow %s", miss)
				}
				continue
			}
			if miss != "" || len(p.Traversal.Entry) != 1 {
				t.Fatalf("%x %x: %s", b, off, miss)
			}
			w := p.Traversal.Entry[0]
			start := uint32(b-0x7e)*65536 + off
			if w.Kind != ir.WorkRAM || w.First != start || w.End != start+2 {
				t.Fatalf("%x %x %+v", b, off, w)
			}
		}
	}
}
