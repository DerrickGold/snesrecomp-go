package script

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
)

// Keep real decoded operands and branch displacements. Only the dataflow
// inside a single handler matters here, so control steps need no C bodies.
func fieldBlock(t *testing.T, code ...byte) *block {
	t.Helper()
	b := &block{head: 0x8200, ops: make(map[uint16]step)}
	for off := 0; off < len(code); {
		pc := b.head + uint16(off)
		i, err := cpu65816.Decode(code, off, pc, 0x80, 0, 0)
		if err != nil || i == nil {
			t.Fatalf("decode at %04x: %v", pc, err)
		}
		i.M, i.X = 0, 0
		text, _ := Operation(i)
		b.ops[pc] = step{i: i, code: text, next: pc + uint16(i.Length)}
		off += int(i.Length)
	}
	return b
}

func TestFieldGuardJoins(t *testing.T) {
	for _, slot := range []byte{0x21, 0x22} {
		// BNE right; LDX $21; BRA join; right: LDX slot
		// join: LDA $02,X; STA $04,X; RTS
		b := fieldBlock(t, 0xd0, 4, 0xa6, 0x21, 0x80, 2, 0xa6, slot, 0xb5, 2, 0x95, 4, 0x60)
		guard := b.fieldGuards()
		if slot == 0x21 {
			if strings.Count(guard, "sr_sc_word(") != 1 ||
				!strings.Contains(b.ops[b.head+8].code, "sr_sc_even(") ||
				!strings.Contains(b.ops[b.head+10].code, "sr_sc_put(") {
				t.Fatalf("lost shared slot at join: %s", guard)
			}
		} else if guard != "" {
			t.Fatalf("overlapping slots do not denote the same pointer: %s", guard)
		}
	}

	// A later backedge must invalidate a previously plausible index.
	// LDX $21; loop: LDA $02,X; STA $04,X; INX; BNE loop; RTS
	b := fieldBlock(t, 0xa6, 0x21, 0xb5, 2, 0x95, 4, 0xe8, 0xd0, 0xf9, 0x60)
	if guard := b.fieldGuards(); guard != "" {
		t.Fatalf("retained the pre-loop X on the backedge: %s", guard)
	}
	// Only one arm stores to the high byte of $21. A fresh LDX below
	// the join must not use the value checked at entry.
	b = fieldBlock(t, 0xd0, 2, 0x85, 0x22, 0xa6, 0x21, 0xb5, 2, 0x95, 4, 0x60)
	if guard := b.fieldGuards(); guard != "" {
		t.Fatalf("reloaded a partially overwritten slot after the join: %s", guard)
	}
}

func TestFieldGuardRegisterLifetime(t *testing.T) {
	// LDX $43; TXY; STA $43; LDA $02,X; STA $0003,Y
	// LDX $43; LDA $08,X; STA $0A,X; RTS
	b := fieldBlock(t, 0xa6, 0x43, 0x9b, 0x85, 0x43, 0xb5, 2, 0x99, 3, 0,
		0xa6, 0x43, 0xb5, 8, 0x95, 10, 0x60)
	original := b.ops[b.head+12].code
	guard := b.fieldGuards()
	if strings.Count(guard, "sr_sc_word(") != 1 ||
		!strings.Contains(b.ops[b.head+5].code, "sr_sc_even(cpu,x+") ||
		!strings.Contains(b.ops[b.head+7].code, "sr_sc_put_odd(cpu,y+") ||
		b.ops[b.head+12].code != original {
		t.Fatalf("a pointer store must invalidate reloads, not the live registers: %s", guard)
	}

	for _, call := range [][]byte{{0x20, 0, 0x92}, {0xfc, 0, 0x90}} {
		// Copies in both X and Y, as well as a subsequent reload, must
		// become unavailable across direct and indexed short calls.
		code := append([]byte{0xa6, 0x43, 0x9b}, call...)
		for _, suffix := range [][]byte{
			{0xb5, 0, 0x95, 2, 0xb9, 4, 0, 0x99, 6, 0, 0x60},
			{0xa6, 0x43, 0xb5, 8, 0x95, 10, 0x60},
		} {
			if guard := fieldBlock(t, append(code, suffix...)...).fieldGuards(); guard != "" {
				t.Fatalf("retained provenance across %x: %s", call, guard)
			}
		}
	}
}

func TestFieldGuardFoldedWrites(t *testing.T) {
	// The projection fast path is represented by one TXY step spanning
	// multiple instructions. Its internal scratch writes can alias a later
	// pointer load even when the cursor itself is restored.
	b := fieldBlock(t, 0x9b, 0x64, 0x24, 0xbb, 0xa6, 0x24, 0xb5, 2, 0x95, 4, 0x60)
	st := b.ops[b.head]
	st.next = b.head + 4
	st.code = "y=x; sr_sc_store(cpu,0x24,0); x=y;"
	b.ops[b.head] = st
	delete(b.ops, b.head+1)
	delete(b.ops, b.head+3)
	if guard := b.fieldGuards(); guard != "" {
		t.Fatalf("treated a folded transaction as a bare TXY: %s", guard)
	}
}

func TestFieldGuardWordAccess(t *testing.T) {
	// An unaligned pointer slot is valid. Overwrite it before the first
	// indexed access, then copy through alternating even and odd fields.
	// LDX $21; STZ $21; LDA $00,X; STA $03,X; LDA $03,X; STA $04,X
	b := fieldBlock(t, 0xa6, 0x21, 0x64, 0x21, 0xb5, 0, 0x95, 3, 0xb5, 3, 0x95, 4, 0x60)
	guard := b.fieldGuards()
	var body strings.Builder
	for _, pc := range keys(b.ops) {
		body.WriteString(b.ops[pc].code)
	}
	for _, helper := range []string{"sr_sc_even(", "sr_sc_odd(", "sr_sc_put(", "sr_sc_put_odd("} {
		if !strings.Contains(body.String(), helper) {
			t.Fatalf("missing %s in %s", helper, body.String())
		}
	}
	cc, err := exec.LookPath("cc")
	if err != nil {
		t.Skip("C compiler required")
	}
	src := runtimeHeader + `
#endif
#include <assert.h>
static int run(CpuState *cpu) {
    uint16 x, a; uint8 p=0; unsigned n,z;
` + guard + body.String() + `
    return 1;
slow:
    return 0;
}
int main(void) {
    static _Alignas(2) uint8 ram[0x2000], before[0x2000];
    CpuState cpu={.ram=ram};
    for (unsigned base=0; base<0x10000; base++) {
        for (unsigned i=0; i<sizeof ram; ++i) ram[i]=(uint8)(i*37u + 13u);
        ram[0x21]=base; ram[0x22]=base>>8;
        memcpy(before,ram,sizeof ram);
        if ((base & 1u) || base+5u >= sizeof ram) {
            assert(!run(&cpu));
            assert(!memcmp(before,ram,sizeof ram));
        } else {
            before[0x21]=before[0x22]=0;
            unsigned lo=before[base], hi=before[base+1];
            before[base+3]=lo;
            before[base+4]=lo;
            before[base+5]=hi;
            assert(run(&cpu));
            assert(!memcmp(before,ram,sizeof ram));
        }
    }
    return 0;
}
`
	dir := t.TempDir()
	file, bin := filepath.Join(dir, "fields.c"), filepath.Join(dir, "fields")
	if err := os.WriteFile(file, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), cc, "-std=c11", "-O2", "-DSNESRECOMP_COMPACT_SHIPPING=1",
		"-DSNESRECOMP_FAST_BUS=0", "-I../../runtime/include", file, "-o", bin).CombinedOutput(); err != nil {
		t.Fatalf("cc: %v\n%s", err, out)
	}
	if out, err := exec.CommandContext(t.Context(), bin).CombinedOutput(); err != nil {
		t.Fatalf("machine: %v\n%s", err, out)
	}
}
