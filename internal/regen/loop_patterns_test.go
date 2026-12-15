package regen

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
)

// A synthetic word scatter. The table, source lanes, bank pair, loop
// bound, mask and scratch locations are deliberately independent.
func TestLoopPatternReport(t *testing.T) {
	image := make([]byte, 0x8000)
	cfg := "bank = 00\n"
	add := func(pc int, code []byte) {
		copy(image[pc-0x8000:], code)
		cfg += fmt.Sprintf("func Probe%04X %04X entry_mx:0,0\n", pc, pc)
	}
	prefix := []byte{0x08, 0xc2, 0x30, 0xf4, 0x7e, 0x2a, 0xab} // PHP, REP, PEA, PLB
	leave := []byte{0xab, 0x28, 0x60}
	load := []byte{0xa0, 16, 0, 0xb1, 0x68, 0x0a, 0xa8, 0xb9, 0x10, 0x22, 0x85, 0x24}
	add(0x8100, slices.Concat(prefix, load, []byte{0xb1, 0x24}, leave))
	// Same operations, but not the same data flow. Smash Y before
	// indexing the table or overwrite only the high byte of the pointer.
	add(0x8200, slices.Concat(prefix, load[:7], []byte{0xa0, 1, 0}, load[7:], []byte{0xb1, 0x24}, leave))
	add(0x8300, slices.Concat(prefix, load, []byte{0xe2, 0x20, 0x64, 0x25, 0xb1, 0x24}, leave))
	body := slices.Concat(prefix, []byte{0xa9, 7, 0, 0x85, 0x31, 0xa2, 0, 0})
	outer := len(body)
	body = append(body, load...)
	inner := len(body)
	body = append(body, 0xa0, 6, 0, 0xb1, 0x24, 0x9d, 0x50, 0x10, 0xc8, 0xc8, 0xb1, 0x24, 0x9d, 0x50, 0x11,
		0xe8, 0xe8, 0xc6, 0x31, 0xf0, 8, 0x8a, 0x29, 14, 0)
	body = append(body, 0xd0, byte(inner-len(body)-2), 0x80, byte(outer-len(body)-4))
	body = append(body, leave...)
	add(0x8400, body)
	bad := slices.Clone(body)
	bad[inner+18] = 0x35 // decrement a different cell
	add(0x8500, bad)
	bad = slices.Clone(body)
	bad[inner+15] = 0xaa // TAX clobbers the induction register
	add(0x8600, bad)
	bad = slices.Clone(body)
	bad[inner+25] = 0xf0 // wrong condition on the inner backedge
	add(0x8700, bad)
	bad = slices.Clone(body)
	bad[inner+10] = 0xa5 // payload comes from the pointer slot, not through it
	add(0x8800, bad)
	// Two nested JSRs. A callee writes the index, so the latch alone
	// cannot prove the number of iterations.
	add(0x8900, []byte{0xa0, 4, 0, 0x5a, 0x20, 0, 0x8a, 0x7a, 0xc8, 0xc8, 0xc0, 20, 0, 0xd0, 0xf4, 0x60})
	add(0x8a00, []byte{0x20, 0, 0x8b, 0x60})
	add(0x8b00, []byte{0xa8, 0x60})
	dir := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("bank00.cfg", []byte(cfg))
	write("image.sfc", image)
	write("compact-code.json", []byte(`"shipping"`))
	var native regions.Graph
	for _, packed := range []bool{false, true} {
		if packed {
			write("compact-hot-pcs.txt", []byte("008000\n"))
		}
		o := Options{ConfigDir: dir, ROMPath: filepath.Join(dir, "image.sfc"), OutputDir: filepath.Join(dir, "out"), CompactCode: true, AllowStubs: true,
			ExperimentalPackedFlow: packed, ExperimentalSemanticIR: "gathers,graph-state,region-exits", LoopRegionReport: filepath.Join(dir, "loops.json")}
		if _, err := Run(o); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(o.LoopRegionReport)
		if err != nil {
			t.Fatal(err)
		}
		var g regions.Graph
		if err := json.Unmarshal(raw, &g); err != nil {
			t.Fatal(err)
		}
		if len(g.Lookups) != 2 || len(g.IndexedLoops) != 1 {
			t.Fatalf("packed=%t: lookups %+v, indexed %+v", packed, g.Lookups, g.IndexedLoops)
		}
		for i, p := range g.Lookups {
			if g.Nodes[p.Owner].Start.Address != []uint32{0x8100, 0x8400}[i] || p.Bank != 0x7e || p.ExitDB != 0x2a || p.InputDP != 0x68 ||
				p.TableIndex != (regions.LookupIndex{Mask: 0x7fff, Scale: 2}) || p.DPBytes != 0x6a || p.Table != 0x2210 || !slices.Equal(p.Pointers, []uint32{0x24}) || (p.Loop == nil) != (i == 0) {
				t.Fatalf("bad lookup %+v", p)
			}
		}
		l := g.Lookups[1].Loop
		want := []regions.LookupStore{{Source: 6, Destination: 0x1050, Width: 2}, {Source: 8, Destination: 0x1150, Width: 2}}
		if l.Seed != 7 || l.Mask != 14 || l.Step != 2 || l.Index != ir.X || l.Width != 2 || l.CounterDP != 0x31 || !slices.Equal(l.Stores, want) {
			t.Fatalf("bad scatter %+v", l)
		}
		q := g.IndexedLoops[0]
		if q.Index != ir.Y || q.Step != 2 || q.Seed != 4 || q.Compare == nil || *q.Compare != 20 || len(q.OpenCalls) != 0 ||
			len(q.WritingCalls) != 1 || !slices.Equal(q.StackPairs, q.WritingCalls) || g.Nodes[q.WritingCalls[0]].Start.Address != 0x8903 {
			t.Fatalf("bad call loop %+v", q)
		}
		if !packed {
			native = g
		} else if !reflect.DeepEqual(g.Lookups, native.Lookups) || !reflect.DeepEqual(g.IndexedLoops, native.IndexedLoops) {
			t.Fatal("backend changed the detected patterns")
		}
	}
}
