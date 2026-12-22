package codegen

import (
	"fmt"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

// Every status emitter must assign exactly the width bits in the mask, and
// clear the index high bytes only when the mask narrows them.
func TestStatusAssignmentsFollowMask(t *testing.T) {
	for mask := range 256 {
		for value, op := range []ir.Op{ir.RepFlags{Mask: byte(mask)}, ir.SepFlags{Mask: byte(mask)}} {
			var b strings.Builder
			m, x := uint8(1-value), uint8(1-value)
			if err := lookupOp(&b, op, 0x7e, &m, &x, nil); err != nil {
				t.Fatal(err)
			}
			check := func(text, part string, want bool) {
				t.Helper()
				if strings.Contains(text, part) != want {
					t.Fatalf("%T %02x: %q in %s", op, mask, part, text)
				}
			}
			for _, text := range []string{b.String(), regionText(t, op, uint8(1-value))} {
				check(text, fmt.Sprintf("cpu->m_flag = %d;", value), mask&0x20 != 0)
				check(text, fmt.Sprintf("cpu->x_flag = %d;", value), mask&0x10 != 0)
				check(text, fmt.Sprintf("cpu->_flag_C = %d;", value), mask&1 != 0)
				check(text, "cpu->X &= 255u;", value == 1 && mask&0x10 != 0)
			}
			b.Reset()
			if ok := writeLeafStatus(&b, []ir.Op{op}); ok != (mask&^0x30 == 0) {
				t.Fatalf("%T %02x accepted: %t", op, mask, ok)
			} else if ok {
				check(b.String(), fmt.Sprintf("cpu->m_flag = %d;", value), mask&0x20 != 0)
				check(b.String(), fmt.Sprintf("cpu->x_flag = %d;", value), mask&0x10 != 0)
			}
		}
	}
}

func regionText(t *testing.T, op ir.Op, mode uint8) string {
	t.Helper()
	var b strings.Builder
	if err := regionInstruction(&b, []ir.Op{op}, mode, mode, false, nil, 0, 0, false, false); err != nil {
		t.Fatal(err)
	}
	return b.String()
}
