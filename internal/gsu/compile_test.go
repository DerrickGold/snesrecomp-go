package gsu

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGraphBounds(t *testing.T) {
	image := make([]byte, 32768)
	copy(image, []byte{5, 0xfe, 1, 0}) // finite graph despite a back edge
	for _, tc := range []struct {
		size, limit int
		entries     []uint32
	}{
		{0, 4, []uint32{0}}, {32767, 4, []uint32{0}}, {32768, 4, nil},
		{32768, 4, []uint32{0x700000}}, {32768, 2, []uint32{0x8000}},
	} {
		if _, err := Compile(image[:tc.size], tc.entries, tc.limit); err == nil {
			t.Errorf("accepted %+v", tc)
		}
	}
	p, err := Compile(image, []uint32{0x8000, 0x8000}, 3)
	if err != nil || p.Report.Instructions != 3 {
		t.Fatalf("cyclic graph: %v, %v", p, err)
	}
}

func TestDispatchTableBounds(t *testing.T) {
	emit := func(pages ...uint32) string {
		t.Helper()
		roots := make([]uint32, len(pages))
		for i, page := range pages {
			roots[i] = page << dispatchShift
		}
		p, err := Compile(make([]byte, 32768), roots, 2048)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := p.Emit(&out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	// Nonzero base with a hole. Exercise underflow as well as the upper limit.
	indexed := emit(32, 33, 35, 36)
	if !strings.Contains(indexed, "static const SrGsuPageFn pages[5]") {
		t.Fatal("missing compact page index")
	}
	checkProgram(t, []byte(indexed), "testdata/pages.c")
	// Three dense pages, >16 slots per page and >1024 slots in total.
	many := make([]uint32, 66)
	for j := range many {
		many[j] = uint32(j * 16)
	}
	for _, source := range []string{emit(32, 33, 34), emit(32, 33, 34, 96), emit(many...)} {
		if strings.Contains(source, "SrGsuPageFn") || !strings.Contains(source, "switch (page)") {
			t.Fatal("unexpected page index")
		}
	}
}

func TestMappingAndWrap(t *testing.T) {
	rom := make(image, 1<<20)
	rom[0xffff] = 0xf2
	rom[0x8000] = 0x34
	rom[0x8001] = 0x12
	if i := rom.decode(0x01ffff); i.literal != 0x1234 || i.size != 3 {
		t.Fatalf("LoROM wrap: %+v", i)
	}
	rom[0x1ffff] = 0xff
	rom[0x10000] = 0x1c
	rom[0x10001] = 0x82
	if i := rom.decode(0x41ffff); i.literal != 0x821c {
		t.Fatalf("linear wrap: %+v", i)
	}
	if advance(0x41ffff, 1) != 0x410000 || advance(0x010000, -1) != 0x01ffff {
		t.Fatal("changed banks")
	}
}

// All test programs are synthetic. The C reader intentionally accepts only
// the operand byte from a taken delay slot and two ROM data reads.
func TestGeneratedProgram(t *testing.T) {
	image := make([]byte, 32768)
	var roots []uint32
	add := func(pc uint32, code ...byte) {
		copy(image[pc&32767:], code)
		roots = append(roots, pc)
	}
	add(0x8000, 0x9f, 0x15, 4, 0)                                  // fused and all sliced entries
	add(0x8010, 5, 6, 0xa1, 0x11, 0, 0, 0, 0, 0xfe, 0xd1, 0)       // branch, IBT from $8018, INC
	add(0x8020, 0xf2, 3, 0, 0xf0, 0x34, 0x12, 0x32, 0x13, 0x42, 0) // odd lanes
	add(0x8030, 0xfe, 0, 0x90, 0x14, 0xef, 0xde, 0x15, 0xef, 0)    // ROM data latch
	add(0x8040, 0x98, 1, 0)                                        // JMP R8 to unmapped code after delay
	add(0x8050, 0xac, 3, 0x2f, 0x1d, 0xd5, 0x3c, 0xd6, 0)          // LOOP R13 with INC in slot
	add(0x8060, 0x3f, 0x61, 0)                                     // CMP
	add(0x8070, 0x3d, 0x9f, 4, 0)                                  // ALT1 must not fuse away R4
	add(0x8080, 0x9f, 4, 0)
	add(0x8090, 0x3d, 0x98, 0xd3, 0) // LJMP R8, slot executed in old bank
	add(0x010100, 0xd4, 0)
	add(0x80a0, 0x94, 0xff, 0xb0, 0x80, 1, 0xd0, 0)
	copy(image[0xb0:], []byte{0x9b, 0xd1}) // JMP R11, INC in slot
	// Exercise emission and strict compilation of every instruction form.
	for op := 0; op < 256; op++ {
		add(0x9000+uint32(8*op), byte(op), 0, 0, 0)
	}
	p, err := Compile(image, roots, 1024)
	if err != nil {
		t.Fatal(err)
	}
	var source bytes.Buffer
	if err = p.Emit(&source); err != nil {
		t.Fatal(err)
	}
	// IBT/IWT R15,#0 exposes the first sequence through its low mirror, too.
	if p.Report.Q15Fusions != 4 || !strings.Contains(source.String(), "fx_q15(g, 5, 3)") {
		t.Fatalf("unexpected Q15 candidate count %d", p.Report.Q15Fusions)
	}
	checkProgram(t, source.Bytes(), "testdata/check.c")
}

func checkProgram(t *testing.T, source []byte, fixture string) {
	t.Helper()
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	dir := t.TempDir()
	c := filepath.Join(dir, "program.c")
	if err = os.WriteFile(c, source, 0600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "test")
	cmd := exec.Command(cc, "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror", "-I../../runtime/include", c, fixture, "../../runtime/src/snes/gsu.c", "-o", bin)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile: %v\n%s", err, out)
	}
	if out, err := exec.Command(bin).CombinedOutput(); err != nil {
		t.Fatalf("execute: %v\n%s", err, out)
	}
}

func TestRegionHooks(t *testing.T) {
	image := make([]byte, 32768)
	copy(image, []byte{0xd1, 1, 0x4c, 0x4c, 0x3d, 0x4c, 0}) // Plot twice and synchronize via RPIX.
	copy(image[0x10:], []byte{0x9f, 0x15, 4, 0})            // Hook on the interior TO.
	copy(image[0x20:], []byte{5, 1, 0xd0, 0})               // Taken, even though redirect matches linear fetch.
	copy(image[0x30:], []byte{1, 0})
	copy(image[0x40:], []byte{5, 1, 0x9f, 4, 0}) // The fused operation consumes the delay slot.
	roots := []uint32{0x8000, 0x8010, 0x8020, 0x8030, 0x8040}
	unmarked, err := Compile(image, roots, 24)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = unmarked.Emit(&out); err != nil {
		t.Fatal(err)
	}
	if unmarked.Report.Q15Fusions != 2 || strings.Contains(out.String(), "sr_gsu_offer_region") {
		t.Fatal("ordinary translation changed")
	}
	hooks := []uint32{0x8002, 0x8011, 0x8022, 0x8030, 0x8044}
	marked, err := Compile(image, roots, 24, 0x8022, 0x8002, 0x8011, 0x8030, 0x8022, 0x8044)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(marked.Report.Hooks, hooks) || marked.Report.Q15Fusions != 1 || marked.Report.Instructions != unmarked.Report.Instructions {
		t.Fatalf("unexpected graph %#v", marked.Report)
	}
	out.Reset()
	if err = marked.Emit(&out); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "sr_gsu_offer_region") != len(hooks) {
		t.Fatal("unexpected number of offers")
	}
	checkProgram(t, out.Bytes(), "testdata/region.c")
}

// A marked slot and a marked loop must both keep every hook offer. Check
// cross-page and bank-wrapping slots and an unrelated branch target.
func TestPlotLoops(t *testing.T) {
	image := make([]byte, 32768)
	copy(image[0xff:], []byte{0x3c, 0x4c, 0})
	image[0x7fff], image[0] = 0x3c, 0x4c
	copy(image[0x300:], []byte{0x3c, 0x01, 0x4c, 0})
	roots := []uint32{0x80ff, 0xffff, 0x8200, 0x018200, 0x8300}
	p, err := Compile(image, roots, 32)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Report.PlotLoops, []uint32{0x80ff, 0xffff}) {
		t.Fatal(p.Report.PlotLoops)
	}
	var out bytes.Buffer
	if err = p.Emit(&out); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "fx_plot_loop(g, left)") != 2 {
		t.Fatal("missing fast loops")
	}
	checkProgram(t, out.Bytes(), "testdata/plot_loop.c")
	for _, marks := range [][]uint32{{0x8100, 0}, {0x80ff, 0xffff}} {
		marked, err := Compile(image, roots, 32, marks...)
		if err != nil {
			t.Fatal(err)
		}
		if len(marked.Report.PlotLoops) != 0 || marked.Report.Instructions != p.Report.Instructions {
			t.Fatal("hook offers can be skipped", marks)
		}
	}
}
