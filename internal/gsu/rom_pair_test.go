package gsu

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestROMPairProof(t *testing.T) {
	for _, tc := range []struct {
		name  string
		code  []byte
		hook  uint32
		pairs int
	}{
		{"plain", []byte{0xde, 0xef, 0xde}, 0, 1},
		{"decrement", []byte{0xee, 0xef, 0xde}, 0, 1},
		{"high prefetch", []byte{0xde, 0x3d, 0xef, 0xde}, 0, 1},
		{"high with", []byte{0xde, 0x26, 0x3d, 0xef, 0xde}, 0, 1},
		{"high selectors", []byte{0xde, 0xb6, 0x16, 0x3d, 0xef, 0xde}, 0, 1},
		{"high different registers", []byte{0xde, 0xb5, 0x16, 0x3d, 0xef, 0xde}, 0, 0},
		{"high relatch", []byte{0xde, 0x2e, 0x3d, 0xef, 0xde}, 0, 0},
		{"high redirect", []byte{0xde, 0x2f, 0x3d, 0xef, 0xde}, 0, 0},
		{"high selector hook", []byte{0xde, 0x3d, 0xef, 0xde}, 0x8001, 0},
		{"high read hook", []byte{0xde, 0x3d, 0xef, 0xde}, 0x8002, 0},
		{"high increment hook", []byte{0xde, 0x3d, 0xef, 0xde}, 0x8003, 0},
		{"low merge", []byte{0xde, 0x3e, 0xef, 0xde}, 0, 0},
		{"signed byte", []byte{0xde, 0x3f, 0xef, 0xde}, 0, 0},
		{"early byte flags", []byte{0x1e, 0x9e, 0xef, 0xde}, 0, 1},
		{"late carry", []byte{0x1e, 4, 0xef, 0xde}, 0, 0},
		{"late overflow", []byte{0x2e, 0xb0, 0xef, 0xde}, 0, 0},
		{"active selector", []byte{0x1e, 0x16, 0xef, 0xde}, 0, 0},
		{"comparison", []byte{0x1e, 0x3f, 0x61, 0xef, 0xde}, 0, 0},
		{"store", []byte{0x3e, 0xae, 0x50, 0xef, 0xde}, 0, 0},
		{"ROMB", []byte{0xde, 0x3f, 0xdf, 0xef, 0xde}, 0, 0},
		{"latch destination", []byte{0xde, 0x1e, 0xef, 0xde}, 0, 0},
		{"selector hook", []byte{0xde, 0x16, 0xef, 0xde}, 0x8001, 0},
		{"read hook", []byte{0xde, 0x16, 0xef, 0xde}, 0x8002, 0},
		{"increment hook", []byte{0xde, 0x16, 0xef, 0xde}, 0x8003, 0},
		{"shared suffix", []byte{5, 1, 0x26, 0xde, 0xef, 0xde, 1}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := make([]byte, 32768)
			copy(data, tc.code)
			var hooks []uint32
			if tc.hook != 0 {
				hooks = []uint32{tc.hook}
			}
			p, err := Compile(data, []uint32{0x8000}, 32, hooks...)
			if err != nil {
				t.Fatal(err)
			}
			if p.Report.ROMPairs != tc.pairs {
				t.Fatalf("got %d pairs, want %d", p.Report.ROMPairs, tc.pairs)
			}
		})
	}
}

func TestROMPairDifferential(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler unavailable")
	}
	data := make([]byte, 131072)
	// TO R14, ADD R1, TO R6, GETB, INC R14. The complete word variant
	// adds WITH R6, ALT1, GETBH. Also test a distinct high destination.
	first := []byte{0x1e, 0x51, 0x16, 0xef, 0xde}
	copy(data, append(first, 0x26, 0x3d, 0xef))
	copy(data[0x20:], first)
	copy(data[0x40:], append(first, 0xb6, 0x3d, 0x15, 0xef))
	// Exercise both forms of first-latch flag timing. Overwrite the
	// final flags in two fixtures so the readers are the only observers.
	copy(data[0x60:], []byte{0xde, 0x16, 0xef, 0xde})
	copy(data[0x80:], []byte{0xee, 0x16, 0xef, 0xde})
	copy(data[0xa0:], []byte{0xd1, 0xde, 0x16, 0xef, 0xde, 0x52})
	copy(data[0xc0:], append(first, 0x52))
	copy(data[0xe0:], []byte{0x1e, 0x9e, 0x16, 0xef, 0xde})
	copy(data[0x100:], []byte{0x1e, 0xc0, 0x16, 0xef, 0xde})
	copy(data[0x120:], []byte{0x1e, 4, 0x16, 0xef, 0xde})
	copy(data[0x140:], []byte{0x51, 0x2e, 0xb0, 0x16, 0xef, 0xde})
	// GETBH completes a previous low byte. A later GETBH must still
	// consume the new latch. At 81e0 a dynamic WITH redirects TO R14
	// into a MOVE before the ADD, invalidating the static pair.
	high := []byte{0x1e, 0x51, 0x26, 0x3d, 0xef, 0xde}
	copy(data[0x160:], []byte{0xde, 0x26, 0x3d, 0xef, 0xde})
	copy(data[0x180:], high)
	copy(data[0x1a0:], []byte{0xee, 0x26, 0x3d, 0xef, 0xde, 0x52})
	copy(data[0x1c0:], []byte{0xef, 0xde, 0x3d, 0xef, 0xde})
	copy(data[0x1e0:], high)
	copy(data[0x200:], []byte{0xde, 0x26, 0x3d, 0xef, 0xde, 0x26, 0x3d, 0xef})
	var roots []uint32
	for pc := uint32(0x8000); pc <= 0x8200; pc += 0x20 {
		roots = append(roots, pc)
	}
	copy(data[0x220:], wordStream())
	roots = append(roots, 0x8220)
	p, err := compileWithStreams(data, roots, 192)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = p.Emit(&out); err != nil {
		t.Fatal(err)
	}
	if len(p.Report.ROMStreams) != 1 || p.Report.ROMPairs < 15 || !bytes.Contains(out.Bytes(), []byte("g->r[6] = sr_gsu_linear_rom_pair(")) ||
		!bytes.Contains(out.Bytes(), []byte("SR_GSU_PAIR_MERGE_HIGH")) {
		t.Fatalf("missing combined ROM word, %d pairs", p.Report.ROMPairs)
	}
	dir := t.TempDir()
	c := filepath.Join(dir, "program.c")
	if err = os.WriteFile(c, out.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	for _, storage := range []struct{ name, paging, words, shadow string }{
		{"resident", "0", "0", "0"},
		{"shadow", "0", "0", "1"},
		{"paged-byte", "1", "0", "0"},
		{"paged-word", "1", "1", "0"},
	} {
		t.Run(storage.name, func(t *testing.T) {
			bin := filepath.Join(dir, storage.name)
			cmd := exec.Command(cc, "-std=c11", "-O2", "-Wall", "-Wextra", "-Werror",
				"-I../../runtime/include", "-I../../runtime/src/snes", "-DSNESRECOMP_SUPERFX=1", "-DSNESRECOMP_PLATFORM_HOOKS=1",
				"-DSNESRECOMP_ROM_PAGING="+storage.paging, "-DSNESRECOMP_ROM_SHADOW="+storage.shadow,
				"-DSNESRECOMP_ROM_WORD_ACCESS="+storage.words, c, "testdata/rom_pair.c", "../../runtime/src/snes/gsu.c", "-o", bin)
			if log, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("compile: %v\n%s", err, log)
			}
			if log, err := exec.Command(bin).CombinedOutput(); err != nil {
				t.Fatalf("run: %v\n%s", err, log)
			}
		})
	}
}
