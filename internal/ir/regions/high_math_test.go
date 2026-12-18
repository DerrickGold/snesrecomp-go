package regions

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/mathir"
)

// ASL A, CLC, ADC #3. The shift can already have been bundled by an
// earlier pass. The second round uses that scale as an affine input.
func mathBody(width int) [][]ir.Op {
	a, k, v := ir.Value{ID: 1}, ir.Value{ID: 2}, ir.Value{ID: 3}
	return [][]ir.Op{
		{ir.SetFlag{Flag: ir.DF}},
		{ir.ReadReg{Reg: ir.A, Out: a}, ir.Shift{Kind: ir.ASL, Width: width, Src: a, Out: v}, ir.WriteReg{Reg: ir.A, Src: v}},
		{ir.SetFlag{Flag: ir.C}},
		{ir.ReadReg{Reg: ir.A, Out: a}, ir.ConstI{Value: 3, Width: width, Out: k}, ir.Alu{Kind: ir.Add, Width: width, LHS: a, RHS: k, Out: &v}, ir.WriteReg{Reg: ir.A, Src: v}},
	}
}

func mathReport(t *testing.T, width int, body [][]ir.Op) *MathSummary {
	t.Helper()
	b := ret(0x8000, false)
	b.Start.M, b.Last.M = uint8(2-width), uint8(2-width)
	b.Body = body
	g := discover(t, unit(b))
	g.Algorithms = g.Lift()
	if g.Algorithms.Math != nil {
		t.Fatal("ordinary lift eagerly collected math")
	}
	g.DescribePatterns()
	return g.Algorithms.Math
}

func TestMathReport(t *testing.T) {
	for _, width := range []int{1, 2} {
		for _, grouped := range []bool{false, true} {
			body := mathBody(width)
			if grouped {
				body[1] = []ir.Op{ir.ShiftRun{Kind: ir.ASL, Width: width, Count: 3}}
			}
			s := mathReport(t, width, body)
			if s.Blocks != 1 || s.Patterns[mathir.Affine] != 1 || s.Patterns[mathir.Scale] != 1 || len(s.NeedsBinary) != 0 || s.MaxPasses < 2 {
				t.Fatalf("width %d grouped %t: %+v", width, grouped, s)
			}
			if want := []MathExample{{Node: 0, Instruction: 3, Bits: width * 8}}; !slices.Equal(s.Examples[mathir.Affine], want) {
				t.Fatalf("wrong source %+v", s)
			}
		}
	}
}

func TestMathReportGuards(t *testing.T) {
	for _, tc := range []struct {
		name           string
		d, c           ir.Op
		ready, guarded int
	}{
		{"unknown decimal", ir.Nop{}, ir.SetFlag{Flag: ir.C}, 0, 1},
		{"decimal set", ir.SetFlag{Flag: ir.DF, Value: 1}, ir.SetFlag{Flag: ir.C}, 0, 0},
		{"carry from shift", ir.SetFlag{Flag: ir.DF}, ir.Nop{}, 0, 0},
		{"carry set", ir.SetFlag{Flag: ir.DF}, ir.SetFlag{Flag: ir.C, Value: 1}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := mathBody(2)
			body[0][0], body[2][0] = tc.d, tc.c
			s := mathReport(t, 2, body)
			if s.Patterns[mathir.Affine] != tc.ready || s.NeedsBinary[mathir.Affine] != tc.guarded || s.Patterns[mathir.Scale] != 1 {
				t.Fatalf("wrong guard %+v", s)
			}
		})
	}
	body := mathBody(2)
	body[2][0] = ir.SetFlag{Flag: ir.C, Value: 1}
	x := body[3][2].(ir.Alu)
	x.Kind = ir.Sub
	body[3][2] = x
	if s := mathReport(t, 2, body); s.Patterns[mathir.Affine] != 1 {
		t.Fatalf("SBC %v", s)
	}
}

func TestMathSeparatesReadsAndOpaqueValues(t *testing.T) {
	body := mathBody(2)
	body = slices.Insert(body, 2, []ir.Op{ir.Call{}})
	s := mathReport(t, 2, body)
	if s.Patterns[mathir.Affine] != 0 || s.NeedsBinary[mathir.Affine] != 0 || s.NeedsBinary[mathir.Bias] != 1 {
		t.Fatalf("crossed opaque effect %+v", s)
	}
	r := ir.SegRef{Kind: ir.Direct, Offset: 1}
	read := Expression{Op: "load", Width: 2, Address: &r}
	b := ExpressionBlock{Values: []Expression{
		read, read, {Op: "const", Reg: ir.C, Width: 1}, {Op: "const", Reg: ir.DF, Width: 1},
		{Op: "add", Width: 2, Args: []int{0, 1, 2, 3}},
	}}
	g, _ := b.mathGraph()
	if a := g.Analyze(); len(a.Patterns) != 0 {
		t.Fatalf("independent reads became one %v", a)
	}
	b.Values[4].Args[1] = 0
	g, _ = b.mathGraph()
	if a := g.Analyze(); len(a.Patterns) != 1 || a.Patterns[0].Kind != mathir.Scale {
		t.Fatalf("missed repeated value %v", a)
	}
}

func TestMathReportBoundedExamples(t *testing.T) {
	var body [][]ir.Op
	for range 9 {
		body = append(body, mathBody(2)...)
	}
	s := mathReport(t, 2, body)
	if n := len(s.Examples[mathir.Affine]); n != 3 || s.Patterns[mathir.Affine] != 9 {
		t.Fatal(s)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var out MathSummary
	if err := json.Unmarshal(raw, &out); err != nil || out.Patterns[mathir.Affine] != 9 {
		t.Fatal(err, string(raw))
	}
}

// A narrow ASL writes only A.low. TAX with a word index sees both bytes,
// so the word INX must not fold into a byte scale-and-bias.
func TestMathMixedWidths(t *testing.T) {
	for _, width := range []int{1, 2} {
		body := append(mathBody(width)[:2], []ir.Op{ir.Transfer{Source: ir.A, Destination: ir.X}}, []ir.Op{ir.IncReg{Reg: ir.X, Delta: 1}})
		s := mathReport(t, width, body)
		if s.Patterns[mathir.Affine] != width-1 || s.Patterns[mathir.Bias] != 2-width {
			t.Fatalf("width %d: %+v", width, s)
		}
	}
}

// Even after reducing x+x and ASL to the same scale, the ADC form
// requires a decimal-mode check. Keep it on the composed result.
func TestMathScaledExtract(t *testing.T) {
	for _, width := range []int{1, 2} {
		for _, double := range []bool{false, true} {
			var body [][]ir.Op
			if double {
				a, y := ir.Value{ID: 1}, ir.Value{ID: 2}
				body = [][]ir.Op{
					{ir.SetFlag{Flag: ir.C}},
					{ir.ReadReg{Reg: ir.A, Out: a}, ir.Alu{Kind: ir.Add, LHS: a, RHS: a, Width: width, Out: &y}, ir.WriteReg{Reg: ir.A, Src: y}},
				}
			} else {
				body = mathBody(width)[1:2]
			}
			body = append(body, []ir.Op{ir.ShiftRun{Kind: ir.LSR, Width: width, Count: 3}})
			s := mathReport(t, width, body)
			direct, guarded := s.Patterns[mathir.ScaledExtract], s.NeedsBinary[mathir.ScaledExtract]
			if direct+guarded != 1 || (guarded == 1) != double {
				t.Fatalf("double %v width %d: %+v", double, width, s)
			}
		}
	}
}
