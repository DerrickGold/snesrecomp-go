package gsu

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// A single compiled handler can represent a group only if both operand
// fetch and instruction semantics match at every register index. Include
// special encodings that interrupt otherwise contiguous families.
func TestRegisterFamilies(t *testing.T) {
	for v := 0; v < 256; v++ {
		op := byte(v)
		family, indexed := scalarFamily(op)
		if !indexed {
			if family != op {
				t.Fatalf("%02x aliases %02x without an index", op, family)
			}
			continue
		}
		if f, ok := scalarFamily(family); !ok || f != family || length(op) != length(family) {
			t.Fatalf("%02x: inconsistent family %02x", op, family)
		}
		body, reset := (instruction{op: family}).operationWith(strconv.Itoa(int(op & 15)))
		want, clear := (instruction{op: op}).operation()
		if body != want || reset != clear {
			t.Fatalf("%02x: wrong indexed operation %q from %02x", op, body, family)
		}
		// RAN ownership is an extra guard outside the arithmetic body.
		access := func(b byte) int {
			switch {
			case b >= 0x30 && b <= 0x3b || b >= 0x40 && b <= 0x4c || b == 0x90:
				return 1
			case b>>4 == 10 || b>>4 == 15:
				return 2
			}
			return 0
		}
		if access(op) != access(family) {
			t.Fatalf("%02x: inconsistent RAM guard", op)
		}
		var call bytes.Buffer
		emitScalarCall(&call, op, "arg")
		suffix := fmt.Sprintf(", %d);", op&15)
		if !strings.HasSuffix(strings.TrimSpace(call.String()), suffix) || strings.Contains(call.String(), "arg") != (length(op) > 1) {
			t.Fatalf("%02x: bad literal/index call %s", op, call.String())
		}
	}
}
