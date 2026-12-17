package regions_test

import (
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

// Use the decoder's actual block boundaries. The BNE over the conditional
// pointer increment is a traced instruction in the load block, whereas the
// increment itself must never appear as an accepted block.
func TestWordStreamTrace(t *testing.T) {
	body := []byte{
		0xb7, 0x30, 0xc8, 0xc8, 0xd0, 0x02, 0xe6, 0x31,
		0xec, 0x40, 0x21, 0xd0, 0xfb, 0xe8, 0x8d, 0x41,
		0x21, 0x8e, 0x40, 0x21, 0xc6, 0x41, 0xd0, 0xe8, 0x60,
	}
	for _, mode := range []string{"native", "packed"} {
		t.Run(mode, func(t *testing.T) {
			g := readerGraph(t, 0, 1, body, mode)
			loops := g.Lift().DeviceLoops
			if len(loops) != 1 {
				t.Fatalf("got %d device loops", len(loops))
			}
			d := loops[0]
			want := regions.WordStream{
				PollPC: 0x8068, Address: 0x2140,
				WordTransfer: regions.WordTransfer{PointerDP: 0x30, CounterDP: 0x41},
				TraceCount:   2, TracePC: [9]uint32{0x806d, 0x8060},
			}
			if got, ok := d.Word(g); !ok || got != want {
				t.Fatalf("word plan %+v, want %+v", got, want)
			}
			reject := func(reason string) {
				t.Helper()
				if got, ok := d.Word(g); ok {
					t.Errorf("accepted %s with %+v", reason, got)
				}
			}
			d.Events[3].Offset = 0x32
			reject("count aliases pointer bank")
			d.Events[3].Offset = 0x41
			side := &g.Nodes[d.Events[8].Node]
			side.StateBarrier = true
			reject("observed rollover")
			side.StateBarrier = false
			poll := &g.Nodes[d.Poll]
			poll.Start.X = 0
			reject("wrong index width")
			poll.Start.X = 1
			poll.Start.M = 1
			reject("wrong payload width")
			poll.Start.M = 0
			refill := &g.Nodes[d.Events[5].Node]
			refill.Next[1] = d.Events[8].Node
			reject("taken rollover")
			refill.Next[1] = poll.Next[0]
			reject("cycle without poll")
			refill.Next[1] = d.Poll
			if got, ok := d.Word(g); !ok || got != want {
				t.Fatal("fixture was not restored")
			}
		})
	}
}
