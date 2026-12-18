package gsu

import (
	"bytes"
	"fmt"
	"slices"
	"testing"
)

func TestMergePlan(t *testing.T) {
	for dst := byte(0); dst < 16; dst++ {
		for selector := byte(0); selector < 8; selector++ {
			o := nativeOp{instruction: instruction{op: 0x70, size: 1},
				operands: operands{src: 3, dst: dst, alt: selector & 3, with: selector&4 != 0}}
			next, ok := o.next()
			uses, defs := o.flags()
			if !ok || next != (operands{}) || o.control() != (dst == 15) ||
				o.registerWrites() != 1<<dst || uses != 0 || defs != flagAll {
				t.Fatalf("incorrect MERGE effects for %+v", o.operands)
			}
		}
	}
	for _, tc := range []struct {
		name string
		code []byte
		live flagSet
	}{
		{"exit", []byte{0x70, 1}, flagAll},
		{"overwritten", []byte{0x70, 0x51}, 0},
		{"ADC", []byte{0x70, 0x3d, 0x51}, flagC},
		{"INC", []byte{0x70, 0xd1}, flagC | flagV},
		{"branch before slot", []byte{0x70, 8, 1, 0x51}, flagSZ},
		{"ROM observation", []byte{0x70, 0xde, 0x51}, flagAll},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := make([]byte, 32768)
			copy(data, tc.code)
			p, err := Compile(data, []uint32{0x8000}, 16)
			if err != nil {
				t.Fatal(err)
			}
			r := p.regions[0x8000]
			if r == nil || r.ops[0].live != tc.live || r.ops[0].beforeSlot || r.ops[0].deferFlags {
				t.Fatalf("wrong flag plan: %+v", r)
			}
		})
	}
}

func TestMergeExecution(t *testing.T) {
	rom := make([]byte, 32768)
	var roots []uint32
	add := func(code ...byte) uint32 {
		off := len(roots) * 32
		copy(rom[off:], code)
		pc := 0x8000 + uint32(off)
		roots = append(roots, pc)
		return pc
	}
	add(0x70, 1)                  // exhaustive result and flag oracle
	jump := add(0x1f, 0x70, 0xd7) // computed R15, then clobber R7 in the slot
	latch := add(0x51, 0x1e, 0x70, 0x16, 0xef, 0xde, 0x51)
	// Both inputs can be unpublished locals. A write can alias either input.
	local := add(0xd7, 0xd8, 0x27, 0x70, 0x28, 0x70, 0x70, 0xd7, 0xd8)
	add(0xb3, 0x17, 0x3f, 0x70, 0x3d, 0x51)
	add(0x3d, 0x28, 0x70, 0x97, 0xde)
	add(0x51, 8, 3, 0x70, 0x52, 0, 0x53)
	add(5, 1, 0x27, 0x70, 0x51) // selector in the branch slot
	// Forward both inputs across an edge, and through a loop-tail clone
	// whose head consumes them before replacing them.
	add(0xd7, 0xd8, 5, 1, 1, 0x70, 0xd7, 0xd8, 0xde)
	loop := add(0x2f, 0x1d, 0x70, 0xf7, 2, 3, 0xf8, 4, 5, 8, 2, 1, 0xd4, 0x3c, 1)
	add(0xde, 0xef, 0xde, 0x70, 0x9f, 4, 0x70)
	word := add(0x41, 0x70, 0xd1, 0xd1, 0x41, 0x70, 0xd1, 0x70, 0x51, 0x70, 0x34)
	clobber := add(0x41, 0x11, 0x70, 0xd1, 0xd1, 0x41, 0x70)
	hook := add(0x51, 0x70, 0xd1) + 1
	for op := byte(6); op < 16; op++ {
		add(0x70, op, 3, 0x51, 0x52, 0, 0x53)
	}
	roots = append(roots, 0x8400)
	p, err := Compile(rom, roots, 512, hook)
	if err != nil {
		t.Fatal(err)
	}
	p.EnableEdgeLocals()
	if !slices.Contains(p.Report.IndirectSites, jump+1) || !p.regions[jump].delayed ||
		!slices.Equal(p.Report.Hooks, []uint32{hook}) || p.regions[hook] != nil {
		t.Fatalf("lost indirect transfer or hook metadata: %+v", p.Report)
	}
	if r := p.regions[latch]; r == nil || r.ops[0].live != flagAll || r.romPairCount(2) != 0 {
		t.Fatalf("hides the incoming flags at the R14 latch: %+v", r)
	}
	const inputs = 1<<7 | 1<<8
	if r := p.regions[local]; r == nil || r.ops[3].localRead&inputs != inputs {
		t.Fatalf("MERGE needs the local inputs: %+v", r)
	}
	if r := p.regions[loop+2]; r == nil || r.tail == nil || r.tail.publish&inputs != inputs {
		t.Fatalf("loop failed to preserve both high-byte sources: %+v", r)
	}
	// The primary region and its short slice both qualify, but replacing
	// the RAM index between the two reads must disqualify the pair.
	if p.regions[word].ops[0].ram.pair == 0 || p.slices[word].ops[0].ram.pair == 0 ||
		p.regions[clobber].ops[0].ram.pair != 0 {
		t.Fatal("incorrect paired read crossing MERGE")
	}
	if p.Report.ROMPairs != 1 || p.Report.Q15Fusions != 1 ||
		p.Report.SliceRegions == 0 || p.Report.PrefixEdges == 0 || p.Report.EdgeLocalLinks == 0 {
		t.Fatalf("adjacent optimizations: %+v", p.Report)
	}
	var out bytes.Buffer
	fmt.Fprintln(&out, "#define SNESRECOMP_GSU_PROFILE 1")
	if err = p.Emit(&out); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(&out, "const unsigned starts[] = {")
	for _, pc := range append(roots, local+3, latch+2) { // enter at interior MERGE labels
		fmt.Fprintf(&out, "0x%x,\n", pc)
	}
	fmt.Fprintln(&out, "0};")
	checkProgram(t, out.Bytes(), "testdata/merge.c")
}
