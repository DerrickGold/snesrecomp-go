package codegen

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Check the C expression used by both native and packed entries against a
// table-driven sum. A successful guard may clear only the exact-clock bit.
func TestClockGuardTokensC(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("clock token conformance requires a C compiler")
	}
	var src strings.Builder
	fmt.Fprintf(&src, `#include <snesrecomp/game/cpu.h>
#include <stdio.h>
static const unsigned bits[] = {%d,%d,%d,%d};
enum { DB_BIT = %d, MAX_MASK = %d };
static uint32 guarded(const CpuState *cpu, unsigned mask, uint32 token, uint16 limit) {
    switch (mask) {
`, ir.ClockA, ir.ClockX, ir.ClockY, ir.ClockD, ir.ClockDB, 2*ir.ClockDB-1)
	for mask := uint8(0); mask <= 2*ir.ClockDB; mask++ {
		fmt.Fprintf(&src, "case %d: return %s;\n", mask, GuardedClockToken(mask, "token", "limit"))
	}
	src.WriteString(`
    default: return token;
    }
}
int main(void) {
    CpuState s = {0};
    for (unsigned mask = 0; mask <= MAX_MASK + 1; ++mask)
    for (unsigned db = 0; db < 256; ++db)
    for (unsigned high = 0; high < 16; ++high) {
        s.A = (high & 1) ? 65535 : 0;
        s.X = (high & 2) ? 0xff10 : 0x10;
        s.Y = (high & 4) ? 0x2000 : 0xff;
        s.D = (high & 8) ? 0x1eff : 1;
        s.DB = db;
        unsigned values[] = {s.A, s.X, s.Y, s.D}, sum = 0;
        for (unsigned i = 0; i < 4; ++i)
            if (mask & bits[i]) sum += values[i];
        for (int delta = -1; delta <= 1; ++delta) {
            uint16 limit = (uint16)(sum + delta);
            int low = db <= 0x3f || (db >= 0x80 && db <= 0xbf);
            int pass = mask && mask <= MAX_MASK && (!(mask & DB_BIT) || low) && sum <= limit;
            for (unsigned exact = 0; exact <= 1; ++exact) {
                uint32 token = (exact << 31) | 0x7f12abcdU;
                uint32 want = pass ? 0x7f12abcdU : token;
                if (guarded(&s, mask, token, limit) != want) {
                    fprintf(stderr, "mask=%u db=%u high=%u limit=%u exact=%u\n", mask, db, high, (unsigned)limit, exact);
                    return 1;
                }
            }
        }
    }
    return 0;
}
`)
	dir := t.TempDir()
	source, bin := filepath.Join(dir, "check.c"), filepath.Join(dir, "check")
	if err := os.WriteFile(source, []byte(src.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(cc, "-O2", "-std=gnu11", "-I", "../../runtime/include", source, "-o", bin).CombinedOutput(); err != nil {
		t.Fatalf("compile clock guards: %v\n%s", err, out)
	}
	if out, err := exec.Command(bin).CombinedOutput(); err != nil {
		t.Fatalf("clock guard mismatch: %v\n%s", err, out)
	}
}
