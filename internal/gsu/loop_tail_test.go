package gsu

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// R13 points at the LDW. The branch samples the ADD result before its
// slot replaces it. SBK at the join uses either the load or the store
// address, after the index has changed. Both delay slots observe R15.
func tailDiamond() []byte {
	return []byte{
		0x2f, 0x1d,
		0x47, 0xd7, 0xd7, 0x53, 0x0b, 5, 0x5f,
		0xd1, 0x38, 0xd8, 0xd8,
		0x90, 0x12, 0x42, 0x3c, 0x5f,
	}
}

func TestLoopTailPlan(t *testing.T) {
	data := make([]byte, 32768)
	copy(data, tailDiamond())
	p, err := Compile(data, []uint32{0x8000}, 64)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Report.LoopTails, []uint32{0x8002}) ||
		p.Report.TailRegions != 3 || p.Report.TailInstructions != 15 {
		t.Fatalf("unexpected loop tails %+v", p.Report)
	}
	graph := p.regions[0x8002].tail
	if graph.credit != 21 || graph.publish != 1<<1|1<<2|1<<7|1<<8 {
		t.Fatalf("expected both arms and a full LDW continuation, got %+v", graph)
	}
	var b strings.Builder
	graph.emit(&b)
	body := b.String()
	for _, check := range []string{"left >= 21 && g->r[12] != 1 && g->r[13] == 0x8002",
		"if (taken) goto tail_", "while (left >= 21", "goto block_8002;", "branch_value", "g->ramaddr = tmp7;"} {
		if !strings.Contains(body, check) {
			t.Fatalf("missing %s\n%s", check, body)
		}
	}
	// SBK consumes the two possible addresses. The terminal LDW's
	// address, all status writes and R0 die in the next head.
	if strings.Count(body, "g->ramaddr = ") != 2 || strings.Contains(body, "g->r[0] =") ||
		strings.Contains(body, "fx_sz(") || strings.Contains(body, "fx_sum") ||
		strings.Contains(body, "fx_next(") {
		t.Fatalf("failed to eliminate intermediate work\n%s", body)
	}
}

func TestLoopTailExclusions(t *testing.T) {
	for _, tc := range []struct {
		name   string
		offset int
		op     byte
		hook   uint32
	}{
		{"hook in one arm", 0, 0x2f, 0x800a},
		{"hook on delay slot", 0, 0x2f, 0x8011},
		{"register-selected ROM callback", 14, 0x1e, 0},
		{"explicit ROM callback", 9, 0xde, 0},
		{"counter write", 9, 0xdc, 0},
		{"loop target write", 17, 0xdd, 0},
		{"pending selector", 17, 0x3d, 0},
		{"plot", 9, 0x4c, 0},
		{"indirect exit", 9, 0x98, 0},
		{"looping arm", 7, 0xfa, 0},
		{"missing arm", 7, 0x40, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := make([]byte, 32768)
			copy(data, tailDiamond())
			data[tc.offset] = tc.op
			var hooks []uint32
			if tc.hook != 0 {
				hooks = []uint32{tc.hook}
			}
			p, err := Compile(data, []uint32{0x8000}, 64, hooks...)
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(p.Report.LoopTails, 0x8002) {
				t.Fatal("unsafe tail was specialized")
			}
		})
	}
	data := make([]byte, 32768)
	// Place the same loop at every possible cut. Even after placement
	// exactly one graph must still be split, with no direct tail across it.
	var roots []uint32
	for pc := uint32(0x80f8); pc <= 0x83f8; pc += 256 {
		roots = append(roots, pc)
		copy(data[pc&32767:], tailDiamond())
	}
	p, err := Compile(data, roots, 256)
	if err != nil {
		t.Fatal(err)
	}
	if p.bias != 0 || len(p.Report.LoopTails) != 3 || slices.Contains(p.Report.LoopTails, 0x83fa) {
		t.Fatal("tail crossed a dispatch page")
	}
}

func TestLoopTailBounds(t *testing.T) {
	data := make([]byte, 32768)
	var starts []uint32
	for j := 0; j < 40; j++ {
		copy(data[j*32:], tailDiamond())
		starts = append(starts, uint32(0x8000+j*32))
	}
	p, err := Compile(data, starts, 2048)
	if err != nil {
		t.Fatal(err)
	}
	if p.Report.TailInstructions > tailCloneBudget || len(p.Report.LoopTails) != tailCloneBudget/15 {
		t.Fatalf("clone budget lost %+v", p.Report)
	}
	for j, pc := range p.Report.LoopTails {
		if pc != starts[j]+2 {
			t.Fatalf("nondeterministic choice at index %d: %x", j, pc)
		}
	}
}

func TestLoopTailDifferential(t *testing.T) {
	image := make([]byte, 32768)
	var entries, starts, targets []uint32
	add := func(prefix, body []byte) {
		pc := uint32(0x8000 + 64*len(starts))
		head := pc + 2
		code := append([]byte{0x2f, 0x1d}, prefix...)
		copy(image[pc&32767:], append(code, body...))
		targets = append(targets, head)
		starts = append(starts, head+uint32(len(prefix)))
		entries = append(entries, pc, starts[len(starts)-1])
	}
	add(nil, tailDiamond()[2:])
	// The continuation invokes a ROM reader before overwriting S/Z or
	// the RAM latch. All incoming state must be published in this case.
	add([]byte{0xde, 0x3d, 0x54, 0x90}, tailDiamond()[2:])
	// The branch slot uses carry after BCC. The other arm contains a
	// wide multiply with implicit R4/R6 and a fused Q15 in the join.
	add(nil, []byte{
		0x3d, 0x52, 0x0c, 5, 4,
		0xd6, 0x3d, 0x9f, 0xd4,
		0x9f, 0x15, 4, 0x34, 0x3c, 0xd6,
	})
	// A live SBK in the head, two adjacent words and a fixed odd
	// address reached from just one arm. Leave a dynamic latch last.
	add(nil, []byte{
		0x90, 0x47, 0xd7, 0xd7, 0x47, 0x3f, 0x61, 8, 5, 0xd1,
		0x3d, 0xf3, 0xff, 0x7f,
		0x90, 0x38, 0x3c, 0x90,
	})
	// A nonempty prefix before the delay slot is consumed by the slot.
	// MOVES supplies S and V for a signed branch. FROM R15 must
	// select the prefetched destination as the source for the store.
	add(nil, []byte{
		0x2a, 0xb3, 0xbf, 6, 3, 0x33,
		0xda, 0xd3,
		0x8b, 0x93, 0x3c, 0x94,
	})
	// SMS consumes the prior iteration's R1 before IBT overwrites it.
	// WITH R15 is still in effect across BNE and consumed by TO R5.
	add(nil, []byte{
		0x3e, 0xa1, 0x03, 0xa1, 0x20, 0x2f, 8, 3, 0x15,
		0xd2, 0xd2,
		0xd1, 0x35, 0x3c, 0xd1,
	})
	// Every static condition, including C/V.
	for op := byte(6); op <= 15; op++ {
		add(nil, []byte{0x3d, 0x51, op, 4, 0xd4, 0x25, 0xb3, 0x90, 0x3d, 0x65, 0x3c, 4})
	}
	// Include a second copy straddling a nominal 1 KiB boundary.
	// All scalar, direct, short-grant and live-R13 checks run on this
	// rotated output too, including a sparse indexed dispatch table.
	copy(image[0x17f8:], tailDiamond())
	entries = append(entries, 0x97f8, 0x97fa, 0xa000, 0xa400)
	starts = append(starts, 0x97fa)
	targets = append(targets, 0x97fa)
	entries = append(entries, 0x83f0) // mismatched R13
	p, err := Compile(image, entries, 2048)
	if err != nil {
		t.Fatal(err)
	}
	if p.bias == 0 || p.dispatch(0x97fa) != p.dispatch(0x9808) {
		t.Fatal("expected a rotated group")
	}
	var source bytes.Buffer
	source.WriteString("#define SNESRECOMP_GSU_PROFILE 1\n")
	if err = p.Emit(&source); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(&source, "const unsigned tails[][3] = {")
	for i, pc := range starts {
		r := p.regions[pc]
		if r == nil || r.tail == nil {
			t.Fatalf("missing graph for case %d at %x: %+v", i, pc, p.Report)
		}
		fmt.Fprintf(&source, "{0x%x,0x%x,%d},\n", pc, targets[i], r.tail.credit)
	}
	fmt.Fprintln(&source, "{0,0,0}};")
	checkProgram(t, source.Bytes(), "testdata/loop_tail.c")
}
