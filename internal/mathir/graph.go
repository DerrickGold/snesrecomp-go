// Package mathir recognizes fixed-width arithmetic from value dependencies.
// The caller owns state, ordering and flags. A match is not permission to
// discard a register write, move an input load or skip a scheduler exit.
package mathir

type ID int // 0 is absent
type Op string

const (
	Input Op = "input"
	Const Op = "const"
	Add   Op = "add"
	Sub   Op = "sub"
	Mul   Op = "mul"
	SMul  Op = "signed-wide-mul"
	Shl   Op = "shl"
	LShr  Op = "lshr"
	And   Op = "and"
	Or    Op = "or"
	Xor   Op = "xor"
	Trunc Op = "trunc"
	ZExt  Op = "zext"
	SExt  Op = "sext"

	ScaledExtract Op = "scaled-extract"
	Q15           Op = "q15"
	Scale         Op = "scale"
	Bias          Op = "bias"
	Affine        Op = "affine"
	MulAdd        Op = "multiply-add"
	Reduction     Op = "reduction"
	Dot           Op = "dot"
)

type Node struct {
	Op    Op
	Bits  int
	A, B  ID
	Value uint32
}

type Graph struct {
	nodes []Node
}

func (g *Graph) Node(i ID) Node {
	if i <= 0 || int(i) > len(g.nodes) {
		return Node{}
	}
	return g.nodes[i-1]
}
func (g *Graph) push(n Node) ID {
	if n.Bits < 1 || n.Bits > 32 {
		return 0
	}
	g.nodes = append(g.nodes, n)
	return ID(len(g.nodes))
}

// Each input has a distinct identity. Reuse the ID only if the value
// is unchanged. Two reads at the same address are separate by default.
func (g *Graph) Input(bits int) ID { return g.push(Node{Op: Input, Bits: bits}) }
func (g *Graph) Constant(bits int, v uint32) ID {
	if bits < 1 || bits > 32 {
		return 0
	}
	return g.push(Node{Op: Const, Bits: bits, Value: v & ((uint32(1) << bits) - 1)})
}
func (g *Graph) Unary(op Op, bits int, a ID) ID {
	w := g.Node(a).Bits
	if w == 0 {
		return 0
	}
	switch op {
	case Trunc:
		if w <= bits {
			return 0
		}
	case ZExt, SExt:
		if w >= bits {
			return 0
		}
	default:
		return 0
	}
	return g.push(Node{Op: op, Bits: bits, A: a})
}
func (g *Graph) Binary(op Op, bits int, a, b ID) ID {
	x, y := g.Node(a), g.Node(b)
	if x.Bits == 0 || x.Bits != y.Bits {
		return 0
	}
	switch op {
	case SMul:
		if bits != 2*x.Bits {
			return 0
		}
	case Q15:
		if bits != 16 || x.Bits != 16 {
			return 0
		}
	case Add, Sub, Mul, Shl, LShr, And, Or, Xor:
		if x.Bits != bits {
			return 0
		}
	default:
		return 0
	}
	return g.push(Node{Op: op, Bits: bits, A: a, B: b})
}
