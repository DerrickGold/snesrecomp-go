package gsu

import (
	"bytes"
	"slices"
	"testing"
)

func TestEvenRAMWords(t *testing.T) {
	image := make([]byte, 32768)
	var roots []uint32
	add := func(pc uint32, root bool, code ...byte) {
		copy(image[pc-0x8000:], code)
		if root {
			roots = append(roots, pc)
		}
	}
	// Counted copy loop: both pointers start even and step by two.
	add(0x8000, true, 0xf7, 0x00, 0x10, 0xf8, 0x00, 0x20, 0xac, 16, 0x2f, 0x1d,
		0x47, 0xd7, 0xd7, 0x38, 0xd8, 0xd8, 0x3c, 0x01, 0x00)
	// DDA tail: R8 = R7 + 2*R2 stays even although R2 changes on one arm.
	add(0x8020, true, 0xf7, 0x00, 0x30, 0xa2, 5, 0xa1, 0, 0xa3, 3, 0xa4, 7, 0xa5, 1,
		0xa6, 1, 0xa0, 0, 0xac, 32, 0x2f, 0x1d,
		0xb7, 0x18, 0x52, 0x28, 0x52, 0xb1, 0x38, 0x64, 0x0d, 0x04, 0x01,
		0x53, 0x22, 0x56, 0x21, 0x55, 0x3c, 0x01, 0x00)
	// An odd constant pointer outside any loop keeps the byte lanes.
	add(0x8050, true, 0xf7, 0x01, 0x10, 0x47, 0xd7, 0xd7, 0x47, 0x00)
	// A pointer from the launch state: the dispatch entry and the edge
	// from the loop's preheader test it.
	add(0x8060, true, 0xac, 4, 0x2f, 0x1d, 0x45, 0xd5, 0xd5, 0x3c, 0x01, 0x00, 0x01)
	// A loop around a LINK call. The loop is cyclic through the call's
	// continuation. The callee is not part of the loop.
	add(0x8070, true, 0xf7, 0x00, 0x40, 0xac, 4, 0x2f, 0x1d,
		0x94, 0xff, 0x90, 0x80, 0x01, 0x3c, 0x01, 0x00, 0x01)
	add(0x8090, false, 0x47, 0xd7, 0xd7, 0x37, 0x9b, 0x01)
	// A pointer stepping by one contradicts its own back edge.
	add(0x80a0, true, 0xf7, 0x00, 0x60, 0xac, 8, 0x2f, 0x1d, 0x47, 0xd7, 0x3c, 0x01, 0x00)
	// R3+R4 is even when both are odd: the tests check their sum.
	add(0x80b0, true, 0xac, 4, 0x2f, 0x1d, 0xb3, 0x15, 0x54, 0x45, 0xd3, 0xd3, 0x3c, 0x01, 0x00, 0x01)
	// SBK stores back through the even latch of the preceding load.
	add(0x80c0, true, 0xf5, 0x00, 0x50, 0xac, 4, 0x2f, 0x1d,
		0x45, 0xd0, 0x90, 0xd5, 0xd5, 0x3c, 0x01, 0x00, 0x01)
	var report Report
	candidate := pairCheck(t, image, roots, func(p *Program) {
		p.EnableRAMParity()
		report = p.Report
	}, "")
	want := []uint32{0x800a, 0x8035, 0x8064, 0x80b4, 0x80c7}
	if !slices.Equal(report.EvenWordGuards, want) {
		t.Errorf("guards %x, want %x", report.EvenWordGuards, want)
	}
	// Copy loop (2), DDA tail and its original body (2), launch pointer
	// (1), sum (1), SBK with its load (2).
	if report.EvenWordAccesses != 8 {
		t.Errorf("%d even accesses", report.EvenWordAccesses)
	}
	// Two preheaders without facts, and the DDA's original back edge.
	if report.EvenWordChecks != 3 {
		t.Errorf("%d edge checks", report.EvenWordChecks)
	}
	for _, text := range []string{
		"fx_ram_word(ram_bank, (g->r[7]", // odd constant and callee
		"&& !((g->r[5]) & 1)",            // dispatch guard
		"!((g->r[5]) & 1) && left >=",    // preheader edge check
		"&& !((g->r[3] ^ g->r[4]) & 1)",
	} {
		if !bytes.Contains(candidate, []byte(text)) {
			t.Errorf("missing %s", text)
		}
	}
}

// A selector in a branch slot changes the first literal load into a RAM
// read. Its result can be odd even though the shared suffix also runs
// after an ordinary load of the even literal.
func TestEvenRAMPrefixJoin(t *testing.T) {
	image := make([]byte, 32768)
	copy(image, []byte{5, 2, 0x3d, 0, 0xa5, 2, 0x45, 0xe2, 8, 0xfa, 1, 0})
	pairCheck(t, image, []uint32{0x8000, 0x8004}, func(p *Program) {
		p.EnableRAMParity()
		if p.Report.PrefixEdges == 0 {
			t.Fatal("missing prefix join")
		}
		if p.Report.EvenWordAccesses != 0 {
			t.Error("joined prefix allowed an unproved halfword")
		}
	}, "ram[4] = 5; ram[5] = 0; g->r[2] = 3;")
}

// LINK in a delay slot sees the prefetched target as its PC. In this
// example R11 becomes odd even though the slot's next PC plus one is even.
func TestEvenRAMSlotLink(t *testing.T) {
	image := make([]byte, 32768)
	copy(image, []byte{0xa2, 3, 5, 4, 0x91, 0, 0, 0, 0x4b, 0xe2, 8, 0xfc, 1, 0})
	pairCheck(t, image, []uint32{0x8000}, func(p *Program) {
		p.EnableRAMParity()
		if p.Report.EvenWordChecks != 1 {
			t.Errorf("LINK slot parity needs a guard, got %d", p.Report.EvenWordChecks)
		}
	}, "")
}

// The first INC may initially omit flag publication because the second
// edge always reaches a DEC with enough credit. If that edge later gains
// a parity test, the ordered execution can now stop before the DEC.
func TestEvenRAMRemoteKill(t *testing.T) {
	image := make([]byte, 32768)
	copy(image, []byte{0xd1, 5, 1, 1, 5, 1, 1, 0x45, 0xe2, 8, 0xfc, 1, 0})
	pairCheck(t, image, []uint32{0x8000}, func(p *Program) {
		r := p.regions[0x8000]
		if r == nil || len(r.edges) != 1 || !r.edges[0].skipFlags {
			t.Fatalf("missing remote flag kill: %+v", r)
		}
		p.EnablePairedBranches()
		p.EnableEdgeLocals()
		p.EnableRAMParity()
		if len(p.regions[0x8004].evenChecks) == 0 || r.edges[0].skipFlags {
			t.Error("guarded edge did not invalidate remote flag kill")
		}
	}, "g->r[2] = 3;")
}

// The first branch tests random S/Z. Only its taken edge enters a loop
// whose pointer needs a runtime parity guard.
func TestEvenRAMPairedEntry(t *testing.T) {
	image := make([]byte, 32768)
	copy(image, []byte{0xa2, 3, 8, 4, 1, 0xd1, 1, 0, 0x45, 0xd5, 0xd5, 0xe2, 8, 0xfa, 1, 0xd5, 1, 0})
	pairCheck(t, image, []uint32{0x8000}, func(p *Program) {
		p.EnablePairedBranches()
		p.EnableLoopComponents()
		p.EnableEdgeLocals()
		p.EnableRAMParity()
		r := p.regions[0x8000]
		if r == nil || !r.pairedBranch || len(r.evenChecks) != 1 {
			t.Fatalf("missing guarded paired branch: %+v", r)
		}
	}, "")
}

func TestEvenRAMAfterLoopCloning(t *testing.T) {
	image := make([]byte, 32768)
	code, _ := guardedFixture(false, true)
	copy(image, code)
	run := func(parityFirst bool) []byte {
		p, err := Compile(image, []uint32{0x8000}, 128)
		if err != nil {
			t.Fatal(err)
		}
		if parityFirst {
			p.EnableRAMParity()
			if p.Report.EvenWordAccesses == 0 {
				t.Fatal("missing early halfwords")
			}
		}
		p.EnableGuardedLoops()
		p.EnableRAMParity()
		if len(p.Report.GuardedLoops) == 0 {
			t.Fatal("missing guarded loop")
		}
		var out bytes.Buffer
		if err := p.Emit(&out); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	if !bytes.Equal(run(true), run(false)) {
		t.Error("private loop clone inherited unguarded halfword assumptions")
	}
}
