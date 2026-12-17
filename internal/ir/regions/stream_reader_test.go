package regions_test

import (
	"fmt"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

// Feed a real decoder and lowerer, including a caller prefix outside the
// summary. Discover must identify which return goes with each call.
func readerGraph(t *testing.T, m, x uint8, body []byte, mode string) *regions.Graph {
	t.Helper()
	image := make(rom.Image, 0x8000)
	copy(image, []byte{0xeb, 0x20, 0x60, 0x80, 0xeb, 0x20, 0x60, 0x80, 0x60})
	copy(image[0x60:], body)
	var units []*regions.Unit
	for _, pc := range []uint16{0x8000, 0x8060} {
		c := codegen.NewContext()
		switch mode {
		case "native":
			c.Compact = codegen.NewCompactCatalog()
		case "packed":
			c.Compact = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{})
		}
		if c.Compact != nil {
			c.Compact.Semantic = codegen.SemanticOptions{Live: true, GraphState: true}
		}
		r, err := emitter.EmitFunction(image, 0, pc, m, x, emitter.FunctionOptions{
			Codegen: c, InventoryLoops: true, StripEntryNames: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		units = append(units, r.LoopUnit)
	}
	g, err := regions.Discover(units)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestStreamReader(t *testing.T) {
	for _, mode := range []string{"plain", "native", "packed"} {
		for _, tc := range []struct {
			m, x  uint8
			body  []byte
			wrap  bool
			value uint16
		}{
			{0, 0, []byte{0xb7, 0x47, 0xc8, 0x60}, false, 0},
			{0, 1, []byte{0xb7, 0x47, 0xc8, 0x60}, false, 0},
			{1, 0, []byte{0xb7, 0x47, 0xc8, 0x60}, false, 0},
			{1, 1, []byte{0xb7, 0x47, 0xc8, 0x60}, false, 0},
			{1, 0, []byte{0xb7, 0x47, 0xc8, 0xd0, 5, 0xa0, 0x35, 0xab, 0xe6, 0x49, 0x60}, true, 0xab35},
			{1, 1, []byte{0xb7, 0x47, 0xc8, 0xd0, 4, 0xa0, 0x96, 0xe6, 0x49, 0x60}, true, 0x96},
		} {
			t.Run(fmt.Sprintf("%s/M%dX%d/wrap=%v", mode, tc.m, tc.x, tc.wrap), func(t *testing.T) {
				g := readerGraph(t, tc.m, tc.x, tc.body, mode)
				count := 0
				for id, n := range g.Nodes {
					p := g.StreamReader(id)
					if n.Site == nil {
						if p != nil {
							t.Fatalf("matched a non-call: %+v", p)
						}
						continue
					}
					if p == nil {
						t.Fatalf("missed call %d, nodes %+v, fragments %+v", id, g.Nodes, g.Fragments)
					}
					r := n.Site.Resumes[0]
					head := g.Nodes[n.Site.Entry]
					want := regions.StreamReader{
						LoadNZ: len(head.Body[0]) == 3, WrapNZ: tc.wrap && len(g.Nodes[head.Next[0]].Body[0]) == 3,
						Call: id, Entry: n.Site.Entry, Resume: r.To, Fragment: r.Fragment, Return: g.Fragments[r.Fragment].Returns[0],
						PointerDP: 0x47, Width: 2 - int(tc.m), IndexWidth: 2 - int(tc.x), Step: 1,
						M: tc.m, X: tc.x, Wrap: tc.wrap, WrapValue: tc.value, ReturnWord: uint16(n.Last.Address + 2),
					}
					if *p != want || g.Nodes[p.Resume].Start.Address != n.Last.Address+3 {
						t.Fatalf("got %+v, want %+v", p, want)
					}
					count++
				}
				if count != 2 {
					t.Fatalf("matched %d calls, want 2", count)
				}
			})
		}
	}
}

func TestStreamReaderCompareLimit(t *testing.T) {
	for _, mode := range []string{"plain", "native", "packed"} {
		for _, limit := range []uint16{0, 0x4920, 0xffff} {
			for _, first := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%04x/bankFirst=%t", mode, limit, first), func(t *testing.T) {
					b := []byte{0xb7, 0x23, 0xc8, 0xc0, byte(limit), byte(limit >> 8), 0xd0, 5}
					if first {
						b = append(b, 0xe6, 0x25, 0xa0, 0x7c, 0x02)
					} else {
						b = append(b, 0xa0, 0x7c, 0x02, 0xe6, 0x25)
					}
					g := readerGraph(t, 1, 0, append(b, 0x60), mode)
					count := 0
					for id, n := range g.Nodes {
						if n.Site == nil {
							continue
						}
						r := g.StreamReader(id)
						if r == nil || !r.Compare || !r.Wrap || r.Limit != limit || r.BankFirst != first || r.WrapValue != 0x27c || r.PointerDP != 0x23 {
							t.Fatalf("lost comparison or rollover order %+v", r)
						}
						count++
					}
					if count != 2 {
						t.Fatalf("matched %d readers", count)
					}
				})
			}
		}
	}
}

func TestStreamReaderDeclines(t *testing.T) {
	for name, tc := range map[string][]byte{
		"wrong comparison register":   {0xb7, 0x47, 0xc8, 0xe0, 0, 0x47, 0xd0, 5, 0xe6, 0x49, 0xa0, 0x22, 0x33, 0x60},
		"comparison wrong carry slot": {0xb7, 0x47, 0xc8, 0xc0, 0, 0x47, 0xd0, 5, 0xe6, 0x48, 0xa0, 0x22, 0x33, 0x60},
		"short pointer":               {0xb1, 0x47, 0xc8, 0x60},
		"no post increment":           {0xb7, 0x47, 0x60},
		"other index":                 {0xb7, 0x47, 0xe8, 0x60},
		"decrement":                   {0xb7, 0x47, 0x88, 0x60},
		"extra flag":                  {0xb7, 0x47, 0xc8, 0x18, 0x60},
		"extra store":                 {0xb7, 0x47, 0xc8, 0x85, 0x47, 0x60},
		"inverted branch":             {0xb7, 0x47, 0xc8, 0xf0, 5, 0xa0, 0x35, 0xab, 0xe6, 0x49, 0x60},
		"wrong bank":                  {0xb7, 0x47, 0xc8, 0xd0, 5, 0xa0, 0x35, 0xab, 0xe6, 0x48, 0x60},
		"long return":                 {0xb7, 0x47, 0xc8, 0x6b},
	} {
		t.Run(name, func(t *testing.T) {
			g := readerGraph(t, 1, 0, tc, "plain")
			if p := g.StreamReader(0); p != nil {
				t.Fatalf("matched %+v", p)
			}
		})
	}
	body := []byte{0xb7, 0x47, 0xc8, 0xd0, 5, 0xa0, 0x35, 0xab, 0xe6, 0x49, 0x60}
	// With M clear the INC overwrites the byte after the bank as well.
	if p := readerGraph(t, 0, 0, body, "plain").StreamReader(0); p != nil {
		t.Fatalf("accepted a word bank increment: %+v", p)
	}
	for _, mutate := range []string{
		"hook", "barrier", "return hook", "guarded", "duplicate resume", "resume width", "saved status",
		"mixed width", "dataflow", "extra effect", "wrong branch", "wrong frame", "moved return word",
		"mistyped flags", "site parameter", "caller long", "extra branch", "wrap dataflow"} {
		t.Run(mutate, func(t *testing.T) {
			g := readerGraph(t, 1, 0, body, "plain")
			p := g.StreamReader(0)
			if p == nil {
				t.Fatal("invalid positive fixture")
			}
			n, head := &g.Nodes[p.Call], &g.Nodes[p.Entry]
			switch mutate {
			case "moved return word":
				g.Nodes[p.Return].Exit.Return.OwnFrameWord = true
			case "caller long":
				n.Exit.Call.Long = true
			case "mistyped flags":
				head.Body[0][2] = ir.SetNZ{Width: 2}
			case "site parameter":
				op := head.Body[0][0].(ir.Read)
				op.SiteParameter = &ir.Parameter{}
				head.Body[0][0] = op
			case "extra branch":
				head.Next = append(head.Next, p.Return)
			case "wrap dataflow":
				g.Nodes[head.Next[0]].Body[0][1] = ir.WriteReg{Reg: ir.X}
			case "hook":
				n.Boundary = "hook"
			case "barrier":
				g.Nodes[head.Next[0]].StateBarrier = true
			case "return hook":
				g.Nodes[p.Return].Boundary = "hook"
			case "guarded":
				n.Site.Resumes[0].Guarded = true
			case "duplicate resume":
				n.Site.Resumes = append(n.Site.Resumes, n.Site.Resumes[0])
			case "resume width":
				g.Nodes[p.Resume].Start.M = 0
			case "saved status":
				g.Nodes[p.Resume].PDepth++
			case "mixed width":
				g.Nodes[head.Next[0]].Last.X = 1
			case "dataflow":
				head.Body[0][1] = ir.WriteReg{Reg: ir.A, Src: ir.Value{ID: 379}}
			case "extra effect":
				head.Body[0] = append(head.Body[0], ir.Nop{})
			case "wrong branch":
				head.Next[0], head.Next[1] = head.Next[1], head.Next[0]
			case "wrong frame":
				g.Nodes[p.Return].Exit.Frame = ir.NoFrame
			}
			if got := g.StreamReader(p.Call); got != nil {
				t.Fatalf("matched %+v", got)
			}
		})
	}
}
