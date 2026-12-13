package ir

import "testing"

func testLogic(k AluKind, w, bits, id int, value uint32) []Op {
	c, r, out := Value{id}, Value{id + 1}, Value{id + 2}
	return []Op{ConstI{value, w, c}, ReadReg{A, r}, Alu{Kind: k, LHS: r, RHS: c, Width: w, Out: &out}, WriteReg{A, out, bits}}
}

func TestSemanticLogic(t *testing.T) {
	for _, w := range []int{1, 2} {
		for _, k := range []AluKind{And, Or, Xor} {
			for _, bits := range []int{0, 1, 2} {
				for _, mask := range []uint32{0x7f, 0xff, 0x4000, 0xff03, 0xffff} {
					v := Value{1}
					load := []Op{Read{Width: w, Out: v}, WriteReg{A, v, bits}, SetNZ{v, w}}
					ops, kind := FuseSemantic(load, testLogic(k, w, bits, 2, mask))
					safe := w == 1 || bits == 2 || k == And && mask < 256 || k == Or && mask>>8 == 255
					if (kind != "") != safe {
						t.Fatalf("wrong mask acceptance %d %s %d %x", w, k, bits, mask)
					}
					if !safe {
						continue
					}
					if len(ops) != 5 || ops[1] != load[2] || ops[3].(Alu).LHS != v {
						t.Fatal("lost packed status or source")
					}
					for _, narrow := range []bool{false, true} {
						for value := uint32(0); value < 65536; value++ {
							m := uint32(0xffff)
							if w == 1 {
								m = 255
							}
							write := func(x uint32) uint32 {
								if bits == 1 || bits == 0 && narrow {
									return (x & 255) | 0x5500
								}
								return x
							}
							apply := func(x uint32) uint32 {
								switch k {
								case And:
									return x & mask & m
								case Or:
									return (x | mask) & m
								default:
									return (x ^ mask) & m
								}
							}
							x := value & m
							if apply(write(x)) != apply(x) {
								t.Fatal("different flags or result")
							}
						}
					}
				}
			}
		}
	}
	for _, k := range []AluKind{And, Or, Xor} {
		ops, name := FuseSemantic(testLogic(k, 1, 0, 1, 0x1e), testLogic(k, 1, 0, 4, 0xa7))
		if name != "LOGIC_CHAIN" || ops[0].(ConstI).Value != map[AluKind]uint32{And: 6, Or: 0xbf, Xor: 0xb9}[k] {
			t.Fatal(k)
		}
	}
	if _, k := FuseSemantic(testLogic(Xor, 2, 0, 1, 0x1300), testLogic(Xor, 2, 0, 4, 0x200)); k != "" {
		t.Fatal("live M word")
	}
}
