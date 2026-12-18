package regen

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
)

// Check the generated C and the runtime accessor together. Addresses with
// no body, holes between real slots and aliases must not shift adjacent rows.
func TestSparseDispatchRoundTrip(t *testing.T) {
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("no C compiler")
	}
	rows := make([]codegen.DispatchRow, 16)
	for i := range rows {
		rows[i].Address = uint32(0x174000 + i)
		for mx := range rows[i].Slots {
			if i&(1<<mx) != 0 {
				rows[i].Slots[mx] = fmt.Sprintf("slot%d", mx)
			}
		}
	}
	if got := dispatchSourceWithLayout(rows, false); got != dispatchSource(rows) || strings.Contains(got, "sr_dispatch_pool") {
		t.Fatal("default registry changed")
	}
	for _, n := range []int{0, len(rows)} {
		dir := t.TempDir()
		var b strings.Builder
		b.WriteString(dispatchSourceWithLayout(rows[:n], true))
		for i := 0; i < 4; i++ {
			fmt.Fprintf(&b, "RecompReturn slot%d(CpuState *cpu) { (void)cpu; return RECOMP_RETURN_NORMAL; }\n", i)
		}
		fmt.Fprintf(&b, "int main(void) {\n if (g_dispatch_table_count != %du) return 1;\n", n)
		b.WriteString(`
    SrCallee const slots[] = {slot0, slot1, slot2, slot3};
    for (unsigned i = 0; i < g_dispatch_table_count; ++i) {
        const DispatchEntry *row = &g_dispatch_table[i];
        if (row->pc24 != 0x174000u+i || row->present != i) return 2;
        for (unsigned mx=0; mx<4; ++mx) {
            SrCallee want = i & (1u<<mx) ? slots[mx] : NULL;
            if (sr_dispatch_variant(row, mx) != want) return 3;
        }
    }
    return 0;
}
`)
		src, bin := filepath.Join(dir, "registry.c"), filepath.Join(dir, "check")
		if err := os.WriteFile(src, []byte(b.String()), 0600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(cc, "-std=c11", "-DSNESRECOMP_SPARSE_DISPATCH=1", "-I../../runtime/include", src, "-o", bin).CombinedOutput(); err != nil {
			t.Fatalf("compile: %s: %v", out, err)
		}
		if out, err := exec.Command(bin).CombinedOutput(); err != nil {
			t.Fatalf("registry: %s: %v", out, err)
		}
	}
}
