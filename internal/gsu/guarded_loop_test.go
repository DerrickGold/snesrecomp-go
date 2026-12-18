package gsu

import (
	"bytes"
	"fmt"
	"slices"
	"testing"
)

// The guarded path reads a word, stores a transformed word and probes a
// fixed RAM address *after* the store. A mirrored destination can change
// the path mid-run. The two exits have distinct register effects and use
// the last RAM latch through SBK.
func guardedFixture(rom, branchToLatch bool) ([]byte, int) {
	body := []byte{
		0xef, 0xde, // GETB, INC R14
		0x3d, 0x59, // ADC R9 consumes the previous carry
		0x86, 0x57, 0x50, 0xc0, 0x88, 0x59, // signed chain, double, HIB, scale
		0x15, 0x41, 0x55, 0x32, // R5 = LDW(R1), ADD R5, STW(R2)
		0xd1, 0xd1, 0xd2, 0xd2,
		0x3d, 0xa0, 0x10, 0x53, // LMS R0,(0x20), ADD R3
		0x09, 0, 0x01, // BEQ, displacement, NOP
	}
	if !rom {
		body[0], body[1] = 0xb5, 0x59 // FROM R5, ADD R9
	}
	side := []byte{0xd4, 0x90, 0}
	latch := []byte{0x3c, 0x01, 0xda, 0x90, 0}
	first, second := side, latch
	if !branchToLatch {
		body[len(body)-3] = 0x08 // BNE to the exit
		body[len(body)-1] = 0xd6 // INC R6 changes S/Z after the branch test
		first, second = latch, side
	}
	body[len(body)-2] = byte(1 + len(first)) // skip the slot and first arm
	// Carry the changed source pointer into the RAM-only loop as an
	// unpublished edge local. WITH R15, TO R13 points past this prelude.
	code := append([]byte{0xd1, 0x2f, 0x1d}, body...)
	code = append(code, first...)
	// Two immediate bytes in body cancel the two instructions at the latch.
	return append(code, second...), len(body)
}

func TestGuardedLoopExclusions(t *testing.T) {
	for _, tc := range []struct {
		name     string
		from, to byte
		hook     bool
	}{
		{"hook at head", 0xef, 0xef, true},
		{"hook in body", 0x41, 0x41, true},
		{"hook at latch", 0x3c, 0x3c, true},
		{"counter write", 0xd2, 0xdc, false},
		{"target write", 0xd2, 0xdd, false},
		{"nonlinear ROM", 0xde, 0xee, false},
		{"plot", 0xd2, 0x4c, false},
		{"no store on main path", 0x32, 0x52, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := make([]byte, 32768)
			code, _ := guardedFixture(true, true)
			pos := bytes.IndexByte(code, tc.from)
			code[pos] = tc.to
			copy(data, code)
			var hooks []uint32
			if tc.hook {
				hooks = append(hooks, 0x8000+uint32(pos))
			}
			p, err := Compile(data, []uint32{0x8000}, 128, hooks...)
			if err != nil {
				t.Fatal(err)
			}
			p.EnableGuardedLoops()
			if len(p.Report.GuardedLoops) > 0 {
				t.Fatalf("unsafe loop selected at %x", p.Report.GuardedLoops)
			}
		})
	}
}

func TestGuardedLoopDifferential(t *testing.T) {
	data := make([]byte, 32768)
	const other = 0x83f0 // decoded STOP for an unexpected R13
	roots := []uint32{other}
	var heads []uint32
	var cases bytes.Buffer
	fmt.Fprintf(&cases, "const unsigned other = %#x;\nconst unsigned loops[][3] = {\n", other)
	for i := range 4 {
		pc := uint32(0x8000 + i*64)
		code, steps := guardedFixture(i < 2, i%2 == 0)
		copy(data[pc-0x8000:], code)
		roots = append(roots, pc)
		heads = append(heads, pc+3)
		fmt.Fprintf(&cases, "{%#x,%d,%d},\n", pc+3, steps, 1-i/2)
	}
	fmt.Fprintln(&cases, "{0,0,0}};")
	// A first side exit bypasses INC R14. A second keeps its new latch.
	// Each branch changes Z in the slot, and LOOP's ADD R15 must see
	// either the backedge or the fallthrough, according to the new R12.
	const split = 0x8100
	copy(data[split-0x8000:], []byte{
		0x2f, 0x1d,
		0x41, 0xd1, 0xd1, 0x56, 0x08, 15, 0xd7, // LDW, advance, ADD R6, BNE early, INC R7
		0xef, 0xde, 0x32, 0xd2, 0xd2, 0xe3, 0x09, 9, 0xd8, // GETB, latch, store, advance, DEC R3, BEQ late, INC R8
		0x3c, 0x5f,
		0xa9, 1, 0, // normal
		0xa9, 2, 0, // early
		0xa9, 3, 0, // late
	})
	roots = append(roots, split)
	fmt.Fprintf(&cases, "const unsigned split_head = %#x;\n", split+2)
	for _, extras := range []bool{false, true} {
		t.Run(fmt.Sprintf("math-edge-locals=%t", extras), func(t *testing.T) {
			p, err := (CompileOptions{Math: extras}).Compile(data, roots, 512)
			if err != nil {
				t.Fatal(err)
			}
			p.EnableGuardedLoops()
			if extras {
				p.EnableEdgeLocals()
				for _, head := range heads[2:] {
					if r := p.regions[head]; r == nil || r.inRegs&(1<<1) == 0 {
						t.Fatalf("no incoming R1 at RAM-only head %x", head)
					}
				}
			}
			if len(p.Report.GuardedLoops) != len(heads)+1 || !slices.Contains(p.Report.GuardedLoops, split+2) {
				t.Fatalf("selected %x, want heads %x and %x", p.Report.GuardedLoops, heads, split+2)
			}
			for _, head := range heads {
				if !slices.Contains(p.Report.GuardedLoops, head) {
					t.Fatalf("missing guarded loop at %x", head)
				}
			}
			var source bytes.Buffer
			source.WriteString("#define SNESRECOMP_GSU_PROFILE 1\n#define sr_gsu_peek_rom_stream fixture_peek\n")
			if err := p.Emit(&source); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&source, "const unsigned math_enabled = %t;\n", extras)
			source.Write(cases.Bytes())
			checkProgram(t, source.Bytes(), "testdata/guarded_loop.c")
		})
	}
}
