package gsu

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// Exercise the proof exhaustively over all operand prefixes. A definition
// claimed by the analysis must always lower to a write, including when
// the result flags are already dead. Comparisons and alternate stores
// consume a register but do not replace it.
func TestRegisterWritesMatchLowering(t *testing.T) {
	for opcode := 1; opcode < 256; opcode++ {
		for dst := byte(0); dst < 15; dst++ {
			for prefix := 0; prefix < 8; prefix++ {
				o := nativeOp{instruction: instruction{op: byte(opcode), size: length(byte(opcode))}, operands: operands{src: 2, dst: dst, alt: byte(prefix & 3), with: prefix&4 != 0}}
				if _, ok := o.next(); !ok || o.op == 0x4c || o.control() || o.op == 0x9f && o.alt&1 != 0 {
					continue
				}
				var body bytes.Buffer
				o.emit(&body)
				var writes uint16
				for _, line := range strings.Split(body.String(), "\n") {
					line = strings.TrimSpace(line)
					if !strings.HasPrefix(line, "g->r[") {
						continue
					}
					var reg int
					if _, err := fmt.Sscanf(line, "g->r[%d] =", &reg); err != nil || reg >= 15 {
						t.Fatalf("invalid register write %s", line)
					}
					writes |= 1 << reg
				}
				if got := o.registerWrites(); got != writes {
					t.Fatalf("op %02x alt=%d dst=%d with=%v defined %04x, emitted %04x\n%s", opcode, o.alt, dst, o.with, got, writes, body.String())
				}
			}
		}
	}
}

func TestLocalRegisterLifetimes(t *testing.T) {
	check := func(code []byte, count int, hooks ...uint32) *Program {
		t.Helper()
		rom := make([]byte, 32768)
		copy(rom, code)
		p, err := Compile(rom, []uint32{0x8000}, 64, hooks...)
		if err != nil {
			t.Fatal(err)
		}
		if p.Report.LocalRegisterWrites != count {
			t.Fatalf("%x: got %d shadowed writes, want %d", code, p.Report.LocalRegisterWrites, count)
		}
		return p
	}
	p := check([]byte{0x41, 0x32, 0x51, 0x34, 0x43}, 2)
	var out bytes.Buffer
	p.regions[0x8000].emit(&out)
	s := out.String()
	if strings.Count(s, "g->r[0] =") != 1 || strings.Count(s, "tmp0 =") != 2 || !strings.Contains(s, "fx_sum16(g, tmp0, g->r[1], 0)") || !strings.Contains(s, "ram_mask), tmp0)") {
		t.Fatal(s)
	}
	check([]byte{0x51, 0xde, 0x51}, 0)
	check([]byte{0x51, 0x4c, 0x51}, 0)
	check([]byte{0x51, 0x01, 0x51}, 0, 0x8001)
	check([]byte{0x51, 0x3f, 0x62}, 0)
	check([]byte{0x51, 0x9f, 0x13, 0x04, 0x51}, 2)
	check([]byte{0x51, 0x08, 2, 0x52, 0x53}, 0)
}
