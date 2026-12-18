package gsu

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestPairedBranchProof(t *testing.T) {
	for _, tc := range []struct {
		name string
		code []byte
		want string
	}{
		{"different lengths", []byte{8, 4, 1, 0x52, 1, 0, 0x63, 0xd4, 1}, "if (left >= (taken ? 5 : 4))"},
		{"equal lengths", []byte{8, 4, 1, 0x52, 1, 0, 0x63, 1}, "if (left >= 4)"},
		{"ROMB slot", []byte{0x3f, 8, 4, 0xdf, 0x52, 1, 0, 0x63, 1}, "if (g->rombr < 0x60 && left >= 5)"},
		{"mixed carry observer", []byte{0x62, 13, 4, 1, 0x52, 1, 0, 0x3d, 0x53, 1}, ""},
		{"single destination", []byte{8, 1, 1, 0x52, 1}, ""},
		{"slot selector", []byte{8, 4, 0x22, 0x51, 1, 0, 0x52, 1}, ""},
		{"span target", []byte{8, 4, 1, 0x52, 1, 0, 0x3c, 0x4c, 0x51, 1}, ""},
		{"dynamic loop", []byte{0x2f, 0x1d, 0x51, 0x3c, 1, 0x52, 1}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rom := make([]byte, 32768)
			copy(rom, tc.code)
			p, err := Compile(rom, []uint32{0x8000}, 32)
			if err != nil {
				t.Fatal(err)
			}
			var before, after bytes.Buffer
			r := p.regions[0x8000]
			r.emit(&before)
			if p.Report.PairedBranches != 0 || r.pairedBranch {
				t.Fatal("branch pairing must be opt-in")
			}
			p.EnablePairedBranches()
			p.EnablePairedBranches()
			r.emit(&after)
			if tc.want == "" {
				if p.Report.PairedBranches != 0 || before.String() != after.String() {
					t.Fatalf("unexpected pairing\n%s", after.String())
				}
			} else if p.Report.PairedBranches != 1 || !strings.Contains(after.String(), tc.want) ||
				strings.Contains(after.String(), "taken && left") {
				t.Fatalf("expected a single %q guard\n%s", tc.want, after.String())
			}
		})
	}
}

func TestPairedBranchCredit(t *testing.T) {
	// BCC after ADD. The taken edge kills all flags in two instructions.
	// Fallthrough needs five to kill, but just three to link after publication.
	rom := make([]byte, 32768)
	copy(rom, []byte{0x51, 12, 8, 1, 0xd4, 5, 1, 1, 0x52, 1, 0, 0x63, 1})
	p, err := Compile(rom, []uint32{0x8000}, 32)
	if err != nil {
		t.Fatal(err)
	}
	p.EnablePairedBranches()
	r := p.regions[0x8000]
	var before, after bytes.Buffer
	r.emit(&before)
	s := before.String()
	guard := strings.Index(s, "left >= (taken ? 5 : 8)")
	publish := strings.Index(s, "(void)fx_sum16(g, pending_x")
	fallback := strings.Index(s, "!taken && left >= 6")
	if guard < 0 || publish < guard || fallback < publish ||
		strings.Count(s, "goto block_8004;") != 2 || strings.Count(s, "goto block_800b;") != 1 {
		t.Fatalf("missing shorter edge or wrong flag ordering\n%s", s)
	}
	// A graph pass is free to reorder the two edge records.
	r.edges[0], r.edges[1] = r.edges[1], r.edges[0]
	r.emit(&after)
	if before.String() != after.String() {
		t.Fatalf("pair depends on successor order\n%s", after.String())
	}
}

func TestPairedBranchExecution(t *testing.T) {
	rom := make([]byte, 32768)
	var roots []uint32
	add := func(code ...byte) {
		offset := len(roots) * 32
		copy(rom[offset:], code)
		roots = append(roots, 0x8000+uint32(offset))
	}
	// branch.c checks the selected R15 in the slot and a single dispatch
	// at exactly four instructions for the first eleven cases. Every entry
	// gets all sixteen flag patterns, grants 0..8, and a resumed grant.
	for op := byte(5); op <= 15; op++ {
		add(op, 5, 0x5f, 0x51, 0xe6, 0, 0, 0x52, 0xd7)
	}
	for _, op := range []byte{12, 13} {
		add(0x51, op, 8, 1, 0xd4, 5, 1, 1, 0x52, 1, 0, 0x63, 1)
	}
	add(8, 4, 0xd0, 0x51, 0xde, 0, 0x63, 0xd4, 0xde) // forwarding and observing reader
	add(8, 4, 0x31, 0x52, 1, 0, 0x63, 0x31, 1)       // RAM slot and unequal arms
	add(0x3f, 8, 4, 0xdf, 0x52, 1, 0, 0x63, 1)       // invalid bank forces scalar
	add(0xe6, 8, 0xfd, 0xd1, 0x52, 0x31)             // conditional backedge in a component
	compile := func(pairFirst bool) []byte {
		p, err := Compile(rom, roots, 256)
		if err != nil {
			t.Fatal(err)
		}
		if pairFirst {
			p.EnablePairedBranches()
		}
		p.EnableLoopComponents()
		p.EnableEdgeLocals()
		p.EnablePairedBranches()
		if p.Report.PairedBranches != len(roots)-1 || p.Report.EdgeLocalLinks == 0 || p.Report.LoopComponents == 0 {
			t.Fatalf("missing composed plan: %+v", p.Report)
		}
		var out bytes.Buffer
		fmt.Fprintln(&out, "#define SNESRECOMP_GSU_PROFILE 1")
		if err := p.Emit(&out); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintln(&out, "const uint32_t branch_entries[] = {")
		for _, pc := range roots {
			fmt.Fprintf(&out, "0x%x,\n", pc)
		}
		fmt.Fprintln(&out, "0};")
		return out.Bytes()
	}
	out := compile(true)
	if !bytes.Equal(out, compile(false)) {
		t.Fatal("pairing depends on graph pass order")
	}
	checkProgram(t, out, "testdata/branch.c")
}
