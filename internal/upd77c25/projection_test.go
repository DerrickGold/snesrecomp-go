package upd77c25

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectionRequiresVerifiedFirmware(t *testing.T) {
	p := randomProgram(9)
	source, info := TranslateWithOptions(p, p.image(), TranslateOptions{
		NativeCommands: true, ExtraPhaseLimit: MaxNativePhaseNodes, ProjectionMath: true,
	})
	if info.ProjectionMath || strings.Contains(source, "sr_dsp1_wide") {
		t.Fatal("project specialization escaped its firmware guard")
	}
}

// The firmware and translated source stay local. With an image available this
// checks every state byte against the generic instruction translation in the
// same translation unit, including restored states outside the usual game flow.
func TestProjectionAgainstTranslation(t *testing.T) {
	file := os.Getenv("SNESRECOMP_DSP1_IMAGE")
	if file == "" {
		t.Skip("set SNESRECOMP_DSP1_IMAGE to a local DSP-1 firmware image")
	}
	image, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	p, err := Decode(image, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, opts := range []TranslateOptions{{NativeCommands: true}, {ProjectionMath: true}} {
		src, summary := TranslateWithOptions(p, image, opts)
		if summary.ProjectionMath || strings.Contains(src, "sr_dsp1_wide") {
			t.Fatalf("unexpected specialization with %+v", opts)
		}
	}
	src, summary := TranslateWithOptions(p, image, TranslateOptions{
		NativeCommands: true, ProjectionMath: true,
	})
	if !summary.ProjectionMath || strings.Count(src, "static void NativePhase3ac(") != 1 {
		t.Fatalf("missing or duplicate verified specialization for %s", summary.ImageSHA256)
	}
	// Even a matching file digest cannot authorize mismatched decoded words.
	p.Data[60] ^= 1
	if _, wrong := TranslateWithOptions(p, image, TranslateOptions{NativeCommands: true, ProjectionMath: true}); wrong.ProjectionMath {
		t.Fatal("accepted an altered scale table")
	}

	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "verify.c")
	if err := os.WriteFile(source, []byte(src+projectionCheck), 0600); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "verify")
	if out, err := exec.Command(cc, "-std=c11", "-O2", "-I../../runtime/include", source, "-o", exe).CombinedOutput(); err != nil {
		t.Fatalf("compile projection test: %v\n%s", err, out)
	}
	if out, err := exec.Command(exe).CombinedOutput(); err != nil {
		t.Fatalf("projection state comparison: %v\n%s", err, out)
	}
}

const projectionCheck = `
#include <stdio.h>
#include <string.h>
static uint32_t seed = 1;
static uint32_t next_word(void) {
    seed ^= seed << 13;
    seed ^= seed >> 17;
    seed ^= seed << 5;
    return seed;
}
int main(void) {
    const uint16_t edges[] = {0,0,0,0,1,0xffff,2,0xfffe,0x7fff,0x8000,0x8001,0x4000,
                              0xc000,0x7ffe,0x3fff,0x2000};
    for (unsigned i = 0; i < 262144; ++i) {
        SrUpd77c25State a, b;
        for (size_t j = 0; j < sizeof a; j += 2) {
            uint32_t v = next_word();
            uint16_t word = (i & 2) && (v & 0x10000) ? edges[v & 15] : (uint16_t)v;
            memcpy((unsigned char *)&a + j, &word, 2);
        }
        a.pc = 0x3ac;
        a.rp &= 1023;
        a.sr &= 0x7fff;
        a.flag_a &= 63;
        a.flag_b &= 63;
        a.stalled = 0;
        if (i & 1) {
            a.dp = 0x9c;
            a.acc_a = 0;
            a.l = 1;
            for (unsigned j = 0x9b; j < 0xc0; ++j)
                a.ram[j ^ 0x80] = a.ram[j] & 0x8000 ? 0xffff : 0;
            a.ram[0x4e] = 0;
            a.dr = (uint16_t)(i >> 1);
        }
        memcpy(&b, &a, sizeof a);
        RunWork(&a);
        g_sr_dsp1_program.run(&b);
        if (memcmp(&a, &b, sizeof a) || b.pc != 0x414 || b.stalled) {
            fprintf(stderr, "different projection exit on state %u\n", i);
            return 1;
        }
    }
    return 0;
}
`
