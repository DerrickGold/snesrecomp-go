package mathir

import "slices"

// Terms are original value IDs in evaluation order. A dot product is a
// wrapping sum of products of one kind. A Q15 term truncates independently.
// Its operands, like signed wide multiply operands, are in the input graph.
type Pattern struct {
	Kind  Op
	Root  ID
	Terms []ID
}
type Analysis struct {
	Passes   int
	Patterns []Pattern
	Groups   [][]ID // maximal dot rows sharing a vector
	Signed   []SignedReduction
}

// Analyze keeps the original IDs intact. Each round uses the previous
// round's facts and only visits consumers whose inputs changed. A plain
// add may become a multiply-add, then a longer dot as its other input
// resolves. Every edge points to an older ID, so propagation terminates.
func (g *Graph) Analyze() Analysis {
	var result Analysis
	if len(g.nodes) == 0 {
		return result
	}
	facts := make([]Pattern, len(g.nodes)+1)
	users := make([][]ID, len(facts))
	todo := make([]ID, 0, len(g.nodes))
	for j, n := range g.nodes {
		id := ID(j + 1)
		if n.A == 0 {
			continue
		}
		for _, in := range []ID{n.A, n.B} {
			if in != 0 {
				users[in] = append(users[in], id)
			}
		}
		todo = append(todo, id)
	}
	var changes []Pattern
	queued := make([]int, len(facts))
	for len(todo) > 0 {
		changes = changes[:0]
		for _, id := range todo {
			p := g.match(id, facts)
			if old := facts[id]; old.Kind != p.Kind || !slices.Equal(old.Terms, p.Terms) {
				changes = append(changes, p)
			}
		}
		if len(changes) == 0 {
			break
		}
		result.Passes++
		todo = todo[:0]
		for _, p := range changes {
			facts[p.Root] = p
			for _, id := range users[p.Root] {
				if queued[id] != result.Passes {
					todo = append(todo, id)
					queued[id] = result.Passes
				}
			}
		}
	}
	part := make([]bool, len(facts))
	signedBytes := false
	for _, p := range facts {
		if p.Kind == "" {
			continue
		}
		result.Patterns = append(result.Patterns, p)
		if p.Kind == SMul && g.Node(p.Root).Bits == 16 {
			signedBytes = true
		}
		if p.Kind == Dot {
			n := g.Node(p.Root)
			if facts[n.A].Kind == Dot {
				part[n.A] = true
			}
			if facts[n.B].Kind == Dot {
				part[n.B] = true
			}
		}
	}
	result.Groups = rows(result.Patterns, facts, part)
	if len(result.Groups) > 0 {
		result.Passes++
	}
	if signedBytes {
		result.Signed = g.signedReductions()
		if len(result.Signed) > 0 {
			result.Passes++
		}
	}
	return result
}

func (g *Graph) twice(n Node) ID {
	is := func(id ID, v uint32) bool { k := g.Node(id); return k.Op == Const && k.Value == v }
	switch {
	case n.Op == Add && n.A == n.B, n.Op == Shl && is(n.B, 1), n.Op == Mul && is(n.B, 2):
		return n.A
	case n.Op == Mul && is(n.A, 2):
		return n.B
	}
	return 0
}

func (g *Graph) match(id ID, facts []Pattern) Pattern {
	n := g.Node(id)
	a, b := facts[n.A], facts[n.B]
	p := Pattern{Root: id}
	switch n.Op {
	case Q15, Mul, SMul:
		p.Kind = n.Op
		if n.Op == Mul && (g.Node(n.A).Op == Const || g.Node(n.B).Op == Const) {
			p.Kind = Scale
		}
		p.Terms = []ID{n.A, n.B}
	case Trunc:
		// Only a per-product logical shift followed by extraction of
		// bits 15..30. Shifting a sum of products is a different operation.
		shr := g.Node(n.A)
		product := g.Node(shr.A)
		shift := g.Node(shr.B)
		if n.Bits == 16 && shr.Op == LShr && shr.Bits == 32 && shift.Op == Const && shift.Value == 15 && product.Op == SMul {
			p.Kind = Q15
			p.Terms = []ID{product.A, product.B}
		}
	case LShr:
		k := g.Node(n.B)
		source := g.twice(g.Node(n.A))
		if a.Kind == Scale && source != 0 && k.Op == Const && k.Value > 0 && k.Value < uint32(n.Bits) {
			p.Kind = ScaledExtract
			p.Terms = []ID{source, n.B}
		}
	case Shl:
		k := g.Node(n.B)
		if k.Op == Const && k.Value > 0 && k.Value < uint32(n.Bits) {
			p.Kind = Scale
			p.Terms = []ID{n.A, n.B}
		}
	case Add, Sub:
		p.Kind, p.Terms = g.combine(n, a, b, facts)
	}
	return p
}

func product(op Op) bool { return op == Mul || op == SMul || op == Q15 }

const maxTerms = 8

func (g *Graph) combine(n Node, a, b Pattern, facts []Pattern) (Op, []ID) {
	// Do not commute subtraction, carry in, saturation or a shift through
	// an addition. Such operations can be opaque values in enclosing math.
	if n.Op == Add && n.A == n.B {
		return Scale, []ID{n.A, n.B}
	}
	if n.Op == Add && (product(a.Kind) || a.Kind == Dot) && (product(b.Kind) || b.Kind == Dot) {
		terms := func(p Pattern) []ID {
			if p.Kind == Dot {
				return p.Terms
			}
			return []ID{p.Root}
		}
		x, y := terms(a), terms(b)
		if len(x)+len(y) <= maxTerms && facts[x[0]].Kind == facts[y[0]].Kind {
			return Dot, append(append(make([]ID, 0, len(x)+len(y)), x...), y...)
		}
	}
	if g.Node(n.B).Op == Const || n.Op == Add && g.Node(n.A).Op == Const {
		if a.Kind == Scale || b.Kind == Scale || a.Kind == Affine || b.Kind == Affine {
			return Affine, []ID{n.A, n.B}
		}
		return Bias, []ID{n.A, n.B}
	}
	if product(a.Kind) || product(b.Kind) {
		return MulAdd, []ID{n.A, n.B}
	}
	if a.Kind == Dot || b.Kind == Dot || a.Kind == MulAdd || b.Kind == MulAdd {
		return Reduction, []ID{n.A, n.B}
	}
	return "", nil
}

// A vector identity contains every component, its order and product
// precision. Grouping never authorizes reloading a matrix or reordering
// stores. The caller still checks the row results and their consumers.
func rows(patterns []Pattern, facts []Pattern, part []bool) [][]ID {
	type key struct {
		op     Op
		vector [maxTerms]ID
	}
	var order []key
	index := make(map[key][]ID)
	for _, p := range patterns {
		if p.Kind != Dot || part[p.Root] {
			continue
		}
		for side := range 2 {
			k := key{op: facts[p.Terms[0]].Kind}
			for j, t := range p.Terms {
				k.vector[j] = facts[t].Terms[side]
			}
			list := index[k]
			if len(list) == 0 {
				order = append(order, k)
			} else if list[len(list)-1] == p.Root {
				continue
			}
			index[k] = append(list, p.Root)
		}
	}
	var groups [][]ID
	for _, k := range order {
		list := index[k]
		if len(list) < 2 {
			continue
		}
		// Identical groups have the same first row. Its two vector keys
		// enter order together, so duplicates are always adjacent.
		if len(groups) > 0 && slices.Equal(groups[len(groups)-1], list) {
			continue
		}
		groups = append(groups, list)
	}
	return groups
}
