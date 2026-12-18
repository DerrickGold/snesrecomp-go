package upd77c25

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise both public include paths independently. The generated DSP-1
// projection also tests the guest matrix stride and operand order. The dot
// product reads only arguments and needs no firmware or coefficient table.
func TestSharedDot3Q15(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("requires C compiler")
	}
	const dsp = `#include "snesrecomp/dsp1_program.h"
static const uint16_t kData[1024] = {0};
#define TEST_DSP1 1
`
	for _, tc := range []struct{ name, source string }{
		{"gsu", "#include \"snesrecomp/gsu_ops.h\"\n"},
		{"dsp1", dsp + projection06},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "dot3")
			build := exec.Command(cc, "-std=c11", "-O2", "-I../../runtime/include", "-x", "c", "-", "-o", out)
			build.Stdin = strings.NewReader(tc.source + dot3Check)
			if msg, err := build.CombinedOutput(); err != nil {
				t.Fatalf("compiling %s: %v\n%s", tc.name, err, msg)
			}
			if msg, err := exec.Command(out).CombinedOutput(); err != nil {
				t.Fatalf("checking %s: %v\n%s", tc.name, err, msg)
			}
		})
	}
}

const dot3Check = `
#include <stdio.h>

/* Independent signed oracle. A discarded negative fraction rounds down,
 * whereas C integer division rounds toward zero. */
static int32_t signed_word(uint16_t x) {
    return x < 32768 ? x : (int32_t)x - 65536;
}
static int32_t term(uint16_t a, uint16_t b) {
    int32_t p = signed_word(a) * signed_word(b);
    return p / 32768 - (p % 32768 < 0);
}

static int check(const uint16_t v[6]) {
    uint16_t want = (uint16_t)(term(v[0], v[1]) + term(v[2], v[3]) + term(v[4], v[5]));
#ifdef TEST_DSP1
    uint16_t row[33] = {0};
    row[32] = v[1];
    row[16] = v[3];
    row[0] = v[5];
    uint16_t got = sr_dsp1_dot(row, signed_word(v[0]), signed_word(v[2]), signed_word(v[4]));
#else
    uint16_t got = sr_dot3_q15(v[0], v[1], v[2], v[3], v[4], v[5]);
#endif
    if (got == want) return 0;
    fprintf(stderr, "dot(%04x,%04x,%04x,%04x,%04x,%04x) = %04x, expected %04x\n",
        v[0], v[1], v[2], v[3], v[4], v[5], got, want);
    return 1;
}

int main(void) {
    static const uint16_t edges[] = {0,1,0x3fff,0x4000,0x7fff,0x8000,0x8001,0xc000,0xffff};
    const unsigned n = sizeof edges / sizeof edges[0];
    uint16_t v[6];
    for (unsigned i = 0; i < n*n*n*n*n*n; ++i) {
        unsigned digits = i;
        for (unsigned j = 0; j < 6; ++j) {
            v[j] = edges[digits % n];
            digits /= n;
        }
        if (check(v)) return 1;
    }
    uint32_t seed = 12345;
    for (unsigned i = 0; i < 65536; ++i) {
        for (unsigned j = 0; j < 6; ++j) {
            seed = seed * 1664525u + 1013904223u;
            v[j] = (uint16_t)(seed >> 16);
        }
        if (check(v)) return 1;
    }
    return 0;
}
`
