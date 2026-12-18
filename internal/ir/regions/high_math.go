package regions

import (
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/mathir"
)

// MathSummary counts value patterns across decoder contexts. Inner values can
// contribute to larger expressions. These are candidates, never an instruction
// count or permission to replace bus operations or observable flag writes.
type MathSummary struct {
	Blocks, MaxPasses int
	Patterns          map[mathir.Op]int
	NeedsBinary       map[mathir.Op]int `json:",omitempty"`
	Examples          map[mathir.Op][]MathExample
}

type MathExample struct {
	Node, Instruction, Bits int
	NeedsBinary             bool `json:",omitempty"`
}

// Materialize only while writing a report. Ordinary code generation still
// pays only for the expression blocks requested by individual proofs.
func (p *Program) describeMath() *MathSummary {
	if p.graph == nil {
		return nil
	}
	s := &MathSummary{Patterns: map[mathir.Op]int{}, NeedsBinary: map[mathir.Op]int{}, Examples: map[mathir.Op][]MathExample{}}
	for id := range p.graph.Nodes {
		if !hasArithmetic(p.graph.Nodes[id].Body) {
			continue
		}
		b := p.block(id, true)
		g, roots := b.mathGraph()
		a := g.Analyze()
		found := false
		for _, pat := range a.Patterns {
			x, ok := roots[pat.Root]
			if !ok {
				continue
			}
			found = true
			counts := s.Patterns
			if x.NeedsBinary {
				counts = s.NeedsBinary
			}
			counts[pat.Kind]++
			if len(s.Examples[pat.Kind]) < 3 {
				s.Examples[pat.Kind] = append(s.Examples[pat.Kind], x)
			}
		}
		if found {
			s.Blocks++
			s.MaxPasses = max(s.MaxPasses, a.Passes)
		}
	}
	return s
}

func hasArithmetic(body [][]ir.Op) bool {
	for _, ops := range body {
		for _, op := range ops {
			switch x := op.(type) {
			case ir.IncReg, ir.IncMem, ir.ShiftRun, ir.Shift:
				return true
			case ir.Alu:
				if x.Kind == ir.Add || x.Kind == ir.Sub {
					return true
				}
			}
		}
	}
	return false
}

type mathValue struct {
	id     mathir.ID
	binary bool // depends on a check that decimal mode is clear
}

// The report uses the same register and load identities as the higher IR.
// A fresh input cuts a dependency at an unsupported arithmetic operation.
// Keep the low-byte view of a partial A write available to later byte ops.
func (b *ExpressionBlock) mathGraph() (mathir.Graph, map[mathir.ID]MathExample) {
	var g mathir.Graph
	v := make([]mathValue, len(b.Values))
	low := make(map[mathir.ID]mathValue)
	roots := make(map[mathir.ID]MathExample)
	resize := func(x mathValue, bits int) mathValue {
		a := g.Node(x.id)
		switch {
		case a.Bits == bits || x.id == 0:
			return x
		case a.Op == mathir.Const:
			return mathValue{g.Constant(bits, a.Value), x.binary}
		case a.Bits < bits:
			return mathValue{g.Unary(mathir.ZExt, bits, x.id), x.binary}
		default:
			if y, ok := low[x.id]; ok {
				return y
			}
			y := mathValue{g.Unary(mathir.Trunc, bits, x.id), x.binary}
			low[x.id] = y
			return y
		}
	}
	for i, e := range b.Values {
		bits := 8 * e.Width
		if bits != 8 && bits != 16 {
			continue
		}
		arg := func(j int) mathValue { return resize(v[e.Args[j]], bits) }
		binary := func(op mathir.Op, x, y mathValue) mathValue {
			return mathValue{g.Binary(op, bits, x.id, y.id), x.binary || y.binary}
		}
		lit := func(x int) mathValue { return mathValue{id: g.Constant(bits, uint32(x))} }
		var out mathValue
		switch e.Op {
		case "input", "load":
			out.id = g.Input(bits)
		case "const":
			out = lit(e.Immediate)
		case "transfer":
			out = arg(0)
		case "assign":
			out = arg(0)
			if e.Reg == ir.A && bits == 8 {
				prior := resize(v[e.Args[1]], 16)
				hi := g.Binary(mathir.And, 16, prior.id, g.Constant(16, 0xff00))
				full := g.Binary(mathir.Or, 16, hi, resize(out, 16).id)
				low[full] = out
				out = mathValue{full, prior.binary || out.binary}
			}
		case "increment":
			out = binary(mathir.Add, arg(0), lit(e.Immediate))
		case "asl", "lsr":
			op := mathir.Shl
			if e.Op == "lsr" {
				op = mathir.LShr
			}
			if e.Immediate < bits {
				out = binary(op, arg(0), lit(e.Immediate))
			}
		case "and", "or", "xor":
			out = binary(mathir.Op(e.Op), arg(0), arg(1))
		case "add", "sub":
			// A binary ADC with C clear and SBC with C set lower directly
			// to modular arithmetic. No other carry input can be omitted.
			c, d := b.Values[e.Args[2]], b.Values[e.Args[3]]
			if c.Op != "const" || e.Op == "add" && c.Immediate != 0 || e.Op == "sub" && c.Immediate != 1 ||
				d.Op == "const" && d.Immediate != 0 {
				break
			}
			out = binary(mathir.Op(e.Op), arg(0), arg(1))
			out.binary = out.binary || d.Op != "const"
		}
		if out.id == 0 {
			out.id = g.Input(bits)
		}
		v[i] = out
		switch e.Op {
		case "increment", "asl", "lsr", "add", "sub":
			roots[out.id] = MathExample{b.Node, e.Instruction, bits, out.binary}
		}
	}
	return g, roots
}
