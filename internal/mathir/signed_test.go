package mathir

import (
	"reflect"
	"testing"
)

func TestSignedReductionSharedPartials(t *testing.T) {
	var g Graph
	product := func() ID { return g.Binary(SMul, 16, g.Input(8), g.Input(8)) }
	p, q, r := product(), product(), product()
	bias := g.Input(16)
	partial := g.Binary(Sub, 16, bias, q)
	left := g.Binary(Add, 16, p, partial)
	right := g.Binary(Sub, 16, partial, r)
	tree := g.Binary(Sub, 16, left, right)
	shift := g.Binary(LShr, 16, tree, g.Constant(16, 8))
	low := g.Unary(Trunc, 8, shift)
	scaled := g.Binary(SMul, 16, low, g.Input(8))
	next := g.Binary(Sub, 16, scaled, shift)

	// The shared q is used twice with different enclosing signs. Keep
	// both occurrences and let the consumer follow the original tree.
	want := []SignedReduction{
		{partial, partial, 0, []ID{q}},
		{left, left, 0, []ID{p, q}},
		{right, right, 0, []ID{q, r}},
		{tree, tree, 0, []ID{p, q, q, r}},
		{shift, tree, shift, []ID{p, q, q, r}},
		{scaled, tree, shift, []ID{p, q, q, r}},
		{next, next, 0, []ID{scaled}},
	}
	a := g.Analyze()
	if !reflect.DeepEqual(a.Signed, want) {
		t.Fatalf("got %+v, want %+v", a.Signed, want)
	}
	checkPattern(t, a, scaled, SMul, low, g.Node(scaled).B)
	checkPattern(t, a, partial, MulAdd, bias, q)
	if again := g.Analyze(); !reflect.DeepEqual(a, again) {
		t.Fatal("non-deterministic shared reductions")
	}
}

func TestSignedExtractionAndScaling(t *testing.T) {
	var g Graph
	p := g.Binary(SMul, 16, g.Input(8), g.Input(8))
	q := g.Binary(SMul, 16, g.Input(8), g.Input(8))
	sum := g.Binary(Add, 16, p, q)
	one, two, by := g.Constant(16, 1), g.Constant(16, 2), g.Constant(16, 8)
	double := g.Binary(Add, 16, sum, sum)
	want := []SignedReduction{
		{sum, sum, 0, []ID{p, q}},
		{double, double, 0, []ID{p, q, p, q}},
	}
	for _, source := range []ID{
		sum, double, g.Binary(Shl, 16, sum, one),
		g.Binary(Mul, 16, two, sum), g.Binary(Mul, 16, sum, two),
	} {
		extract := g.Binary(LShr, 16, source, by)
		lo := g.Unary(Trunc, 8, extract)
		scale := g.Binary(SMul, 16, g.Input(8), lo)
		both := g.Binary(SMul, 16, lo, lo)
		for _, root := range []ID{extract, scale, both} {
			want = append(want, SignedReduction{root, sum, extract, []ID{p, q}})
		}
	}
	a := g.Analyze()
	if !reflect.DeepEqual(a.Signed, want) {
		t.Fatalf("got %+v, want %+v", a.Signed, want)
	}
	checkPattern(t, a, sum, Dot, p, q)
	checkPattern(t, a, double, Scale, sum, sum)
}

func TestSignedReductionBarriers(t *testing.T) {
	var g Graph
	x, y := g.Input(16), g.Input(16)
	p := g.Binary(SMul, 16, g.Input(8), g.Input(8))
	sum := g.Binary(Add, 16, p, x)
	k := g.Constant(16, 8)
	for _, bad := range []ID{
		g.Binary(LShr, 16, sum, g.Constant(16, 7)),
		g.Binary(LShr, 16, sum, y),
		g.Binary(LShr, 16, p, k),
		g.Binary(LShr, 16, g.Binary(Shl, 16, sum, g.Constant(16, 2)), k),
		g.Binary(LShr, 16, g.Binary(And, 16, sum, y), k),
	} {
		if bad == 0 {
			t.Fatal("invalid barrier expression")
		}
		g.Binary(SMul, 16, g.Unary(Trunc, 8, bad), g.Input(8))
	}
	wide := g.Binary(SMul, 32, x, y)
	g.Binary(Add, 32, wide, g.Input(32))
	g.Binary(Add, 16, g.Unary(Trunc, 16, wide), y)
	g.Binary(Add, 16, g.Binary(Q15, 16, x, y), x)
	g.Binary(Sub, 16, g.Binary(Mul, 16, x, y), y)
	g.Binary(Add, 16, g.Binary(Xor, 16, p, x), y)
	g.Binary(SMul, 16, g.Unary(Trunc, 8, sum), g.Input(8))
	want := []SignedReduction{{sum, sum, 0, []ID{p}}}
	if got := g.Analyze().Signed; !reflect.DeepEqual(got, want) {
		t.Fatalf("crossed an arithmetic barrier: %+v", got)
	}
}

func TestSignedReductionLimits(t *testing.T) {
	var g Graph
	p := g.Binary(SMul, 16, g.Input(8), g.Input(8))
	acc := p
	for range maxSignedDepth {
		acc = g.Binary(Sub, 16, acc, g.Input(16))
	}
	tooDeep := g.Binary(Add, 16, acc, g.Input(16))
	products := p
	for count := 1; count < maxTerms; count *= 2 {
		products = g.Binary(Add, 16, products, products)
	}
	tooMany := g.Binary(Add, 16, products, p)
	g.Binary(Add, 16, tooMany, p)
	g.Binary(LShr, 16, tooDeep, g.Constant(16, 8))
	g.Binary(LShr, 16, tooMany, g.Constant(16, 8))
	seen := make(map[ID]int)
	for _, s := range g.Analyze().Signed {
		if s.Root == tooDeep || s.Root >= tooMany {
			t.Fatalf("matched unbounded or incomplete reduction %+v", s)
		}
		seen[s.Root] = len(s.Products)
	}
	if seen[acc] != 1 || seen[products] != maxTerms {
		t.Fatalf("lost reductions at the limits: %v", seen)
	}
}
