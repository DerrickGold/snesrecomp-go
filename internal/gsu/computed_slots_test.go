package gsu

import (
	"bytes"
	"testing"
)

func TestComputedSlots(t *testing.T) {
	for _, tc := range []struct {
		name      string
		a, b, add byte
		off       bool
		hook      uint32
		want      bool
	}{
		{"sequential", 0xbf, 0x3e, 0x55, false, 0, true},
		{"reversed selectors", 0x3e, 0xbf, 0x55, false, 0, true},
		{"layout disabled", 0xbf, 0x3e, 0x55, true, 0, false},
		{"wrong address", 0xbf, 0x3e, 0x54, false, 0, false},
		{"other source", 0xb1, 0x3e, 0x55, false, 0, false},
		{"carry input", 0xbf, 0x3f, 0x55, false, 0, false},
		{"hook on add", 0xbf, 0x3e, 0x55, false, 0x8002, false},
		{"hook on slot", 0xbf, 0x3e, 0x55, false, 0x8008, false},
		{"hook after slot", 0xbf, 0x3e, 0x55, false, 0x8009, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rom := make([]byte, 32768)
			copy(rom, []byte{tc.a, tc.b, tc.add, 0x32, 0xd2, 0xd2, 0x1f, 0xef, 0xde, 0xd7, 0xd8})
			var hooks []uint32
			if tc.hook != 0 {
				hooks = append(hooks, tc.hook)
			}
			p, err := (CompileOptions{RegionLayout: !tc.off}).Compile(rom, []uint32{0x8000}, 32, hooks...)
			if err != nil {
				t.Fatal(err)
			}
			alt := p.regions[0x8008]
			if (alt != nil) != tc.want {
				t.Fatalf("unexpected alternate %v", alt)
			}
			if tc.want {
				parent := p.regions[0x8000]
				if parent == nil || !parent.delayed || !parent.ops[len(parent.ops)-1].slot ||
					alt.ops[0].slot || alt.count != 3 || p.Report.AlternateRegions != 1 {
					t.Fatal("computed arrival changed delayed path")
				}
			}
		})
	}
}

func TestComputedSlotsExecution(t *testing.T) {
	rom := make([]byte, 32768)
	// Save PC + 5, enter the byte-selected routine, then pop the saved
	// PC. INC R14 runs both as a slot and as an ordinary instruction.
	copy(rom, []byte{0xbf, 0x3e, 0x55, 0x32, 0xd2, 0xd2, 0x1f, 0xef, 0xde, 0xd7, 0xd8})
	copy(rom[0x20:], []byte{0xe2, 0xe2, 0x1f, 0x42, 1})
	p, err := (CompileOptions{RegionLayout: true}).Compile(rom, []uint32{0x8000, 0x20}, 32)
	if err != nil {
		t.Fatal(err)
	}
	p.EnableEdgeLocals()
	p.EnablePairedBranches()
	var source bytes.Buffer
	source.WriteString("#define SNESRECOMP_GSU_PROFILE 1\n")
	if err := p.Emit(&source); err != nil {
		t.Fatal(err)
	}
	checkProgram(t, source.Bytes(), "testdata/computed_slots.c")
}

func TestComputedSlotSharesLongSuccessor(t *testing.T) {
	rom := make([]byte, 32768)
	copy(rom, []byte{0xbf, 0x3e, 0x55, 0x32, 0xd2, 0xd2, 0x1f, 0xef, 0xde})
	copy(rom[9:], bytes.Repeat([]byte{0xd7}, sliceLimit))
	p, err := (CompileOptions{RegionLayout: true}).Compile(rom, []uint32{0x8000}, 32)
	if err != nil {
		t.Fatal(err)
	}
	alt := p.regions[0x8008]
	if alt == nil || alt.count != 1 || len(alt.edges) != 1 || alt.edges[0].target != 0x8009 || alt.edges[0].count != sliceLimit {
		t.Fatalf("truncated long continuation: %+v", alt)
	}
}
