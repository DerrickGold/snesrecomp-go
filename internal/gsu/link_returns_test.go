package gsu

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestLinkReturnDiscovery(t *testing.T) {
	for _, tc := range []struct {
		name           string
		link, callSlot byte
		callee         []byte
		hook           uint32
		want           bool
	}{
		{"ordinary", 0x94, 1, []byte{0x9b, 1}, 0, true},
		{"writes R11 after prefetch", 0x94, 1, []byte{0x9b, 0xdb}, 0, true},
		{"no LINK", 1, 1, []byte{0x9b, 1}, 0, false},
		{"wrong continuation", 0x93, 1, []byte{0x9b, 1}, 0, false},
		{"call clobber", 0x94, 0xdb, []byte{0x9b, 1}, 0, false},
		{"callee clobber", 0x94, 1, []byte{0xdb, 0x9b, 1}, 0, false},
		{"RPIX clobber", 0x94, 1, []byte{0x1b, 0x3d, 0x4c, 0x9b, 1}, 0, false},
		{"nested LINK", 0x94, 1, []byte{0x92, 0x9b, 1}, 0, false},
		{"LJMP", 0x94, 1, []byte{0x3d, 0x9b, 1}, 0, false},
		{"other register", 0x94, 1, []byte{0x9a, 1}, 0, false},
		{"selector in call slot", 0x94, 0x21, []byte{0x9b, 1}, 0, false},
		{"selector in return slot", 0x94, 1, []byte{0x9b, 0x22}, 0, false},
		{"hook in call", 0x94, 1, []byte{0x9b, 1}, 0x8004, false},
		{"hook at target", 0x94, 1, []byte{0x9b, 1}, 0x8080, false},
		{"hook in slot", 0x94, 1, []byte{0x9b, 1}, 0x8081, false},
		{"hook at continuation", 0x94, 1, []byte{0x9b, 1}, 0x8005, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rom := make([]byte, 32768)
			copy(rom, []byte{tc.link, 0xff, 0x80, 0x80, tc.callSlot, 0xd1, 0xd2})
			copy(rom[0x80:], tc.callee)
			var hooks []uint32
			if tc.hook != 0 {
				hooks = append(hooks, tc.hook)
			}
			p, err := (CompileOptions{RegionLayout: true}).Compile(rom, []uint32{0x8000}, 32, hooks...)
			if err != nil {
				t.Fatal(err)
			}
			got := p.returnTargets(nil)
			if !tc.want {
				if len(got) != 0 || p.Report.GuardedReturns != 0 {
					t.Fatalf("unexpected returns: %x", got)
				}
				return
			}
			if !slices.Equal(got[0x8080], []uint32{0x8005}) || p.Report.GuardedReturns != 1 || p.linkReturns(got) != 0 {
				t.Fatalf("unexpected returns: %x", got)
			}
		})
	}
}

func TestLinkReturnBankAndPlacement(t *testing.T) {
	p := clusterProgram(t, map[uint32][]byte{
		0x8010:  {0x93, 0xaf, 0x90, 1, 0xd2, 0xd3}, // signed IBT R15
		0xff90:  {0x9b, 0xdb},
		0x18010: {0x93, 0xaf, 0x90, 1, 0xd2, 0xd3},
		0x1ff90: {0x9b, 0xdb},
	})
	got := p.returnTargets(nil)
	if !slices.Equal(got[0xff90], []uint32{0x8014}) || !slices.Equal(got[0x1ff90], []uint32{0x18014}) {
		t.Fatalf("cross-bank discovery: %x", got)
	}
	if p.Report.GuardedReturns != 0 || p.linkReturns(got) != 0 {
		t.Fatal("installed a cross-owner link")
	}
	p.owners = map[uint32]uint32{p.dispatch(0xff90): p.dispatch(0x8014), p.dispatch(0x18014): p.dispatch(0x8014)}
	got[0xff90] = append(got[0xff90], 0x18014)
	before := p.Report.DirectEdges
	if p.linkReturns(got) != 1 || p.Report.DirectEdges != before+1 || p.regions[0xff90].edges[0].target != 0x8014 {
		t.Fatal("expected exactly one same-bank, same-owner link")
	}
}

func TestLinkReturnBoundAndBulk(t *testing.T) {
	rom := make([]byte, 32768)
	var roots, want []uint32
	for i := range maxReturnTargets + 3 {
		pc := uint32(0x8000 + i*16)
		copy(rom[i*16:], []byte{0x94, 0xff, 0x80, 0x80, 1, 0xd1, 0xd2})
		roots = append(roots, pc)
		if len(want) < maxReturnTargets {
			want = append(want, pc+5)
		}
	}
	copy(rom[0x80:], []byte{8, 4, 1, 5, 0xfb, 1, 0x9b, 1}) // cycle with one exit
	for range 2 {
		slices.Reverse(roots)
		p, err := (CompileOptions{RegionLayout: true}).Compile(rom, roots, 128)
		if err != nil {
			t.Fatal(err)
		}
		if got := p.returnTargets(nil); !slices.Equal(got[0x8086], want) || p.Report.GuardedReturns != len(want) {
			t.Fatalf("unexpected cap/order: %x", got)
		}
	}
	for _, body := range [][]byte{{0x3c, 0x4c}, {0x31, 0xd1, 0x3c, 0xd1}} {
		p := clusterProgram(t, map[uint32][]byte{
			0x8000: {0x94, 0xff, 0x80, 0x80, 1},
			0x8005: body,
			0x8080: {0x9b, 1},
		})
		if p.linkReturns(p.returnTargets(nil)) != 0 {
			t.Fatal("bulk helper lost first refusal")
		}
	}
}

func TestLinkReturnExecution(t *testing.T) {
	rom := make([]byte, 32768)
	copy(rom, []byte{0x94, 0xff, 0x80, 0x80, 0x5f, 0x41, 0x33, 1, 0xd4})
	copy(rom[0x20:], []byte{0x94, 0xff, 0x80, 0x80, 1, 0xd0, 0xd2, 0xde})
	copy(rom[0x40:], []byte{0x94, 0xff, 0x80, 0x80, 1, 0xd3, 5, 0xf8, 1})
	copy(rom[0x60:], []byte{0xd7, 0xd8})
	// BNE picks between two returns. One slot changes R11, the other
	// reads its prefetch through R15. Both arms have the same cost.
	copy(rom[0x80:], []byte{8, 4, 1, 0x9b, 0xdb, 0, 0x9b, 0x5f})
	roots := []uint32{0x8000, 0x8020, 0x8040, 0x8060}
	for _, compose := range []bool{false, true} {
		p, err := (CompileOptions{RegionLayout: true}).Compile(rom, roots, 64, 0x8007)
		if err != nil {
			t.Fatal(err)
		}
		if p.Report.GuardedReturns != 6 {
			t.Fatalf("missing guarded links: %x", p.returnTargets(nil))
		}
		if compose {
			p.EnableLoopComponents()
			p.EnableEdgeLocals()
			p.EnablePairedBranches()
			if p.Report.LoopComponents == 0 || p.Report.EdgeLocalLinks == 0 || p.Report.PairedBranches == 0 {
				t.Fatalf("unexercised composition: %+v", p.Report)
			}
		}
		var source bytes.Buffer
		fmt.Fprintln(&source, "#define SNESRECOMP_GSU_PROFILE 1")
		if err := p.Emit(&source); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(source.String(), "next == 0x8005 && left >= 4") {
			t.Fatal("missing exact target and successor guard")
		}
		checkProgram(t, source.Bytes(), "testdata/link_returns.c")
	}
}
