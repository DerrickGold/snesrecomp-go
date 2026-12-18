package mathir

// SignedReduction retains the 16-bit Add/Sub tree in Sum. Products lists
// the signed byte multiplies in left-to-right operand order, including
// repeated uses. Other leaves are opaque. Root is Sum, its high-byte
// extraction (possibly after a wrapping double), or a signed multiply
// consuming that byte. Extract identifies the shift in the latter two forms.
type SignedReduction struct {
	Root     ID
	Sum      ID
	Extract  ID
	Products []ID
}

const maxSignedDepth = 8

// Graph IDs are topological. Collect each partial sum once, even when
// several expressions share it. Bound both opaque chains and duplicated
// subtrees. A rejected subtree invalidates the enclosing sum too.
func (g *Graph) signedReductions() []SignedReduction {
	type partial struct {
		depth    int
		products []ID
	}
	values := make([]partial, len(g.nodes)+1)
	isSum := func(id ID) bool {
		return values[id].depth > 0 && len(values[id].products) > 0
	}
	extracted := func(id ID) ID {
		n := g.Node(id)
		k := g.Node(n.B)
		if n.Op != LShr || n.Bits != 16 || k.Op != Const || k.Value != 8 {
			return 0
		}
		if x := g.twice(g.Node(n.A)); isSum(x) {
			return x
		}
		if isSum(n.A) {
			return n.A
		}
		return 0
	}

	var out []SignedReduction
	for j, n := range g.nodes {
		if n.Bits != 16 {
			continue
		}
		root := ID(j + 1)
		var sum, extract ID
		switch n.Op {
		case Add, Sub:
			a, b := values[n.A], values[n.B]
			depth := 1 + max(a.depth, b.depth)
			count := len(a.products) + len(b.products)
			if depth > maxSignedDepth || count > maxTerms {
				values[root].depth = maxSignedDepth + 1
				continue
			}
			values[root].depth = depth
			if count == 0 {
				continue
			}
			products := make([]ID, 0, count)
			values[root].products = append(append(products, a.products...), b.products...)
			sum = root
		case LShr:
			sum, extract = extracted(root), root
		case SMul:
			// Graph.Binary enforces a signed 8 x 8 -> 16 multiply.
			// Even a final scaling multiply can feed a new reduction.
			values[root].products = []ID{root}
			for _, arg := range [...]ID{n.A, n.B} {
				if low := g.Node(arg); low.Op == Trunc {
					if sum = extracted(low.A); sum != 0 {
						extract = low.A
						break
					}
				}
			}
		}
		if sum != 0 {
			out = append(out, SignedReduction{root, sum, extract, values[sum].products})
		}
	}
	return out
}
