package ir

import "testing"

func evaluateLogic(t *testing.T, ops [][]Op, x uint32) uint32 {
	t.Helper()
	for _, ins := range ops {
		s, ok := logicInput(ins)
		if !ok {
			t.Fatal("malformed replacement")
		}
		switch s.op.Kind {
		case And:
			x &= s.k.Value
		case Or:
			x |= s.k.Value
		case Xor:
			x ^= s.k.Value
		default:
			t.Fatal(s)
		}
	}
	return x
}
func TestLogicSearchEquivalent(t *testing.T) {
	// Each bit can represent one of all four unary truth tables. Cover every
	// input value, including all 16-bit inputs for mixed masks.
	for _, w := range []int{1, 2} {
		a, b, c := uint32(0x33), uint32(0x55), uint32(0x99)
		if w == 2 {
			a |= 0xcc00
			b |= 0x5500
			c |= 0x9900
		}
		in := [][]Op{testLogic(And, w, w, 1, a), testLogic(Or, w, w, 4, b), testLogic(Xor, w, w, 7, c)}
		out, n := SearchLogic(in)
		if n != 3 || len(out) != 2 {
			t.Fatal(out, n)
		}
		for x := uint32(0); x < 1<<(w*8); x++ {
			if evaluateLogic(t, out, x) != ((x&a)|b)^c {
				t.Fatalf("width=%d x=%x", w, x)
			}
		}
	}
	for _, i := range []AluKind{And, Or, Xor} {
		for _, j := range []AluKind{And, Or, Xor} {
			for _, k := range []AluKind{And, Or, Xor} {
				in := [][]Op{testLogic(i, 1, 0, 1, 0x33), testLogic(j, 1, 0, 4, 0x55), testLogic(k, 1, 0, 7, 0x99)}
				out, n := SearchLogic(in)
				if n != 3 || len(out) >= 3 || len(out) == 0 {
					t.Fatal(in, out)
				}
				for x := uint32(0); x < 256; x++ {
					if evaluateLogic(t, out, x) != evaluateLogic(t, in, x) {
						t.Fatal(i, j, k, x)
					}
				}
			}
		}
	}
	first := testLogic(And, 1, 0, 1, 0xf0)
	for _, bad := range [][]Op{testLogic(And, 2, 0, 4, 0x77), testLogic(And, 1, 2, 4, 0x77), testLogic(And, 1, 0, 4, 256), {IncReg{Reg: X, Delta: 1}}, nil} {
		if _, n := SearchLogic([][]Op{first, bad}); n != 0 {
			t.Fatal(bad)
		}
	}
}

func TestNormalizeBeamTruthTable(t *testing.T) {
	seg := SegRef{Kind: AbsoluteBank, Offset: 0x4212}
	lda := testVideoLoad(seg)
	mask := testLogic(And, 1, 0, 4, 0xc0)
	inv := testLogic(Xor, 1, 1, 7, 0x80)
	fused, _ := FuseSemantic(lda, mask)
	for _, flag := range []Reg{ZF, N} {
		for take := 0; take <= 1; take++ {
			br := []Op{CondBranch{Flag: flag, TakeIf: take}}
			for _, code := range [][][]Op{{lda, mask, inv, br}, {fused, inv, br}} {
				p, ok := NormalizeBeam(code)
				if !ok {
					t.Fatal(code)
				}
				for x := uint32(0); x < 256; x++ {
					y := x&0xc0 ^ 0x80
					set := y == 0
					if flag == N {
						set = y&128 != 0
					}
					if ((x&p.Mask == p.Bits) == p.Equal) != (set == (take == 1)) {
						t.Fatal(p, x)
					}
				}
			}
		}
	}
	br := []Op{CondBranch{Flag: ZF}}
	for _, bad := range [][][]Op{
		{testVideoLoad(SegRef{Kind: AbsoluteBank, Offset: 0x4211}), inv, br},
		{lda, mask, inv, {CondBranch{Flag: C}}}, {lda, testLogic(Or, 1, 1, 7, 1), br},
		{lda, mask, {Write{Width: 1}}, br}, {lda, testLogic(And, 2, 2, 4, 0xff), br},
	} {
		if _, ok := NormalizeBeam(bad); ok {
			t.Fatal(bad)
		}
	}
}

func TestByteDependencies(t *testing.T) {
	a := SegRef{Kind: WorkRAM, Offset: 1}
	b := SegRef{Kind: WorkRAM, Offset: 3}
	if !independentStore(a, 2, b, 2) || !independentStore(b, 2, a, 2) || independentStore(a, 3, b, 1) || independentStore(a, 0, b, 1) {
		t.Fatal("adjacent or partial overlap")
	}
	b.Kind = Direct
	if independentStore(a, 1, b, 1) || DisjointBytes(0xffffffff, 2, 0xffffffff, 1) {
		t.Fatal("unsafe alias")
	}
}
