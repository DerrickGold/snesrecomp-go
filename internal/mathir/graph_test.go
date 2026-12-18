package mathir

import (
	"reflect"
	"slices"
	"testing"
)

func checkPattern(t *testing.T, a Analysis, root ID, kind Op, terms ...ID) {
	t.Helper()
	for _, p := range a.Patterns {
		if p.Root == root {
			if p.Kind != kind || !slices.Equal(p.Terms, terms) {
				t.Fatalf("value %d: got %+v, want %s with operands %v", root, p, kind, terms)
			}
			return
		}
	}
	t.Fatalf("no %s pattern for value %d", kind, root)
}

func TestComposeQ15Matrix(t *testing.T) {
	var g Graph
	vector := []ID{g.Input(16), g.Input(16), g.Input(16)}
	var rows []ID
	var want []Pattern
	for row := 0; row < 3; row++ {
		var terms []ID
		for col, x := range vector {
			y := g.Input(16)
			// The shared vector can be on either side of the products.
			if row == 2 {
				x, y = y, x
			}
			var p ID
			if row == col {
				wide := g.Binary(SMul, 32, x, y)
				shift := g.Binary(LShr, 32, wide, g.Constant(32, 15))
				p = g.Unary(Trunc, 16, shift)
			} else {
				p = g.Binary(Q15, 16, x, y)
			}
			want = append(want, Pattern{Kind: Q15, Root: p, Terms: []ID{x, y}})
			terms = append(terms, p)
		}
		// Either association yields three products in evaluation order.
		add := func(a, b ID) ID { return g.Binary(Add, 16, a, b) }
		var root ID
		if row == 1 {
			root = add(terms[0], add(terms[1], terms[2]))
		} else {
			root = add(add(terms[0], terms[1]), terms[2])
		}
		rows = append(rows, root)
		want = append(want, Pattern{Kind: Dot, Root: root, Terms: terms})
	}
	a := g.Analyze()
	for _, p := range want {
		checkPattern(t, a, p.Root, p.Kind, p.Terms...)
	}
	if a.Passes < 3 || len(a.Groups) != 1 || !slices.Equal(a.Groups[0], rows) {
		t.Fatalf("expected one group of maximal rows %v, got %v in %d passes", rows, a.Groups, a.Passes)
	}
	if again := g.Analyze(); !reflect.DeepEqual(a, again) {
		t.Fatal("repeat analysis changed the graph's results")
	}
}

func TestQ15RoundingBarriers(t *testing.T) {
	var g Graph
	x, y := g.Input(16), g.Input(16)
	wide := g.Binary(SMul, 32, x, y)
	other := g.Binary(SMul, 32, g.Input(16), g.Input(16))
	accumulated := g.Binary(Add, 32, wide, other)
	unsigned := g.Binary(Mul, 32, g.Unary(ZExt, 32, x), g.Unary(ZExt, 32, y))
	shift := func(p, by ID) ID { return g.Unary(Trunc, 16, g.Binary(LShr, 32, p, by)) }
	k := g.Constant(32, 15)
	bad := []ID{
		shift(wide, g.Constant(32, 14)), shift(wide, g.Input(32)),
		shift(accumulated, k), shift(unsigned, k),
		shift(g.Binary(Add, 32, wide, g.Constant(32, 0x4000)), k),
	}
	q := g.Binary(Q15, 16, x, y)
	for _, product := range bad {
		if product == 0 {
			t.Fatal("invalid test expression")
		}
		g.Binary(Add, 16, q, product)
	}
	g.Binary(Sub, 16, q, g.Binary(Q15, 16, g.Input(16), g.Input(16)))
	g.Binary(Add, 16, q, g.Binary(Mul, 16, x, y))
	a := g.Analyze()
	checkPattern(t, a, accumulated, Dot, wide, other)
	for _, p := range a.Patterns {
		if (p.Kind == Q15 && slices.Contains(bad, p.Root)) || (p.Kind == Dot && p.Root != accumulated) {
			t.Fatalf("crossed a rounding, sign or subtraction boundary: %+v", p)
		}
	}
}

func TestDotGroupNeedsSameOrderedInputs(t *testing.T) {
	var g Graph
	a, b, c := g.Input(16), g.Input(16), g.Input(16)
	row := func(kind Op, x, y ID) ID {
		up := g.Binary(kind, 16, x, g.Input(16))
		down := g.Binary(kind, 16, y, g.Input(16))
		return g.Binary(Add, 16, up, down)
	}
	row(Q15, a, b)
	row(Q15, a, c) // fresh read
	row(Q15, b, a) // different lane order
	row(Mul, a, b) // different precision
	if groups := g.Analyze().Groups; len(groups) != 0 {
		t.Fatalf("grouped incompatible dot products: %v", groups)
	}
}

func TestDotGroupDeduplicatesOnlyIdenticalRows(t *testing.T) {
	var g Graph
	x, y, a, b := g.Input(16), g.Input(16), g.Input(16), g.Input(16)
	p, q := g.Binary(Q15, 16, x, a), g.Binary(Q15, 16, y, b)
	first, second := g.Binary(Add, 16, p, q), g.Binary(Add, 16, p, q)
	// Both [x,y] and [a,b] identify the same pair of row roots.
	if got := g.Analyze().Groups; !reflect.DeepEqual(got, [][]ID{{first, second}}) {
		t.Fatalf("expected one group for repeated products, got %v", got)
	}
	// Distinct groups can share their first two rows and have equal lengths.
	left := g.Binary(Add, 16, p, g.Binary(Q15, 16, y, g.Input(16)))
	right := g.Binary(Add, 16, p, g.Binary(Q15, 16, g.Input(16), b))
	want := [][]ID{{first, second, left}, {first, second, right}}
	if got := g.Analyze().Groups; !reflect.DeepEqual(got, want) {
		t.Fatalf("expected ordered overlapping groups %v, got %v", want, got)
	}
}

func TestScaleAndBiasCompose(t *testing.T) {
	var g Graph
	x, n := g.Input(8), g.Constant(8, 2)
	k := g.Constant(8, 0x103)
	if g.Node(k).Value != 3 {
		t.Fatal("constant escaped its width")
	}
	double := g.Binary(Add, 8, x, x)
	scale := g.Binary(Shl, 8, double, n)
	plus := g.Binary(Add, 8, k, scale)
	minus := g.Binary(Sub, 8, plus, k)
	a := g.Analyze()
	checkPattern(t, a, double, Scale, x, x)
	checkPattern(t, a, scale, Scale, double, n)
	checkPattern(t, a, plus, Affine, k, scale)
	checkPattern(t, a, minus, Affine, plus, k)
}

func TestScaledExtractionAcrossEquivalentDoubles(t *testing.T) {
	var g Graph
	x, one, two := g.Input(16), g.Constant(16, 1), g.Constant(16, 2)
	by := g.Constant(16, 8)
	var valid []ID
	for _, d := range []ID{
		g.Binary(Add, 16, x, x), g.Binary(Shl, 16, x, one),
		g.Binary(Mul, 16, two, x), g.Binary(Mul, 16, x, two),
	} {
		valid = append(valid, g.Binary(LShr, 16, d, by))
	}
	// A different coefficient, shift count or unrelated input cannot
	// stand in for a wrapping double.
	for _, other := range []ID{
		g.Binary(Mul, 16, x, g.Constant(16, 3)),
		g.Binary(Shl, 16, x, two), g.Binary(Add, 16, x, g.Input(16)),
	} {
		g.Binary(LShr, 16, other, by)
	}
	a := g.Analyze()
	for _, id := range valid {
		checkPattern(t, a, id, ScaledExtract, x, by)
	}
	for _, p := range a.Patterns {
		if p.Kind == ScaledExtract && !slices.Contains(valid, p.Root) {
			t.Fatalf("wrong source for scaled extraction: %+v", p)
		}
	}
}

func TestGraphRejectsMalformedValues(t *testing.T) {
	var g Graph
	x, y := g.Input(16), g.Input(8)
	for _, invalid := range []ID{
		g.Input(0), g.Constant(-1, 0), g.Constant(33, 0),
		g.Unary(Trunc, 16, x), g.Unary(ZExt, 8, x), g.Unary(SExt, 32, 0),
		g.Binary(Add, 16, x, y), g.Binary(SMul, 16, x, x),
		g.Binary(Q15, 8, y, y), g.Binary(Q15, 16, 0, x),
		g.Binary(Dot, 16, x, x),
	} {
		if invalid != 0 {
			t.Errorf("accepted malformed value %+v", g.Node(invalid))
		}
	}
}

func TestNestedDotComposition(t *testing.T) {
	var g Graph
	product := func() ID { return g.Binary(Mul, 16, g.Input(16), g.Input(16)) }
	x, y, z, w := product(), product(), product(), product()
	first := g.Binary(Add, 16, x, y)
	second := g.Binary(Add, 16, z, w)
	dot := g.Binary(Add, 16, first, second)
	// A second user of first still needs the independently usable pair.
	input := g.Input(16)
	reduction := g.Binary(Add, 16, input, first)
	mac := g.Binary(Add, 16, input, z)
	a := g.Analyze()
	checkPattern(t, a, first, Dot, x, y)
	checkPattern(t, a, second, Dot, z, w)
	checkPattern(t, a, dot, Dot, x, y, z, w)
	checkPattern(t, a, reduction, Reduction, input, first)
	checkPattern(t, a, mac, MulAdd, input, z)
}
