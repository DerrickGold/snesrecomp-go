package regions

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func block(pc uint32) Block {
	k := ir.HandlerKey{Address: pc}
	return Block{Start: k, Last: k, PCs: []uint32{pc}, Body: [][]ir.Op{{ir.Nop{}}}}
}
func unit(blocks ...Block) *Unit { return &Unit{Key: blocks[0].Start, Blocks: blocks} }
func link(u *Unit, i, j int, kind ir.EdgeKind) {
	t := u.Blocks[j].Start
	u.Blocks[i].Exit.Edges = append(u.Blocks[i].Exit.Edges, ir.FlowEdge{Target: j, Kind: kind, PC: t.Address, M: t.M, X: t.X})
}
func call(pc, target uint32, long bool) Block {
	b := block(pc)
	b.Exit = ir.FlowExit{Frame: ir.CalleeFrame, Call: &ir.Call{SourcePC: &pc, Target: &target, Long: long}}
	return b
}
func ret(pc uint32, long bool) Block {
	b := block(pc)
	b.Exit = ir.FlowExit{Frame: ir.CallerFrame, Return: &ir.Return{SourcePC: &pc, Long: long}}
	return b
}
func discover(t *testing.T, units ...*Unit) *Graph {
	t.Helper()
	g, err := Discover(units)
	if err != nil {
		t.Fatal(err)
	}
	return g
}
func ring() *Unit {
	u := unit(call(0x8100, 0x9000, false), block(0x8103), ret(0x8105, false))
	link(u, 0, 1, ir.FlowResume)
	link(u, 1, 0, ir.FlowTaken)
	link(u, 1, 2, ir.FlowNext)
	return u
}

func TestSharedChildSeparateContinuations(t *testing.T) {
	a := unit(call(0x8100, 0x9000, false), call(0x8103, 0x9000, false), block(0x8106), ret(0x8108, false))
	link(a, 0, 1, ir.FlowResume)
	link(a, 1, 2, ir.FlowResume)
	link(a, 2, 0, ir.FlowTaken)
	link(a, 2, 3, ir.FlowNext)
	b := unit(call(0x9000, 0x129000, true), block(0x9004), ret(0x9006, false), block(0x9007))
	link(b, 0, 1, ir.FlowResume)
	link(b, 1, 2, ir.FlowNext)
	link(b, 1, 3, ir.FlowTaken)
	b.Blocks[3].Exit.Opaque = true
	c := unit(ret(0x129000, true))
	g := discover(t, a, b, c)
	if len(g.Loops) != 1 || len(g.Fragments) != 2 {
		t.Fatal(g.Stats)
	}
	l := g.Loops[0]
	if !reflect.DeepEqual(l.Calls, []Invoke{{0, 0, 1}, {1, 0, 2}}) || !reflect.DeepEqual(l.Exits, []Exit{{2, 3, "branch"}}) {
		t.Fatal(l)
	}
	f := g.Fragments[0]
	if !reflect.DeepEqual(f.Calls, []Invoke{{4, 1, 5}}) || !slices.Equal(f.Returns, []int{6}) || !reflect.DeepEqual(f.Exits, []Exit{{5, 7, "branch"}}) {
		t.Fatal(f)
	}
	if !slices.Equal(g.Expanded(l), []int{0, 1, 2, 4, 5, 6, 8}) || g.Nodes[8].Body[0][0] != (ir.Nop{}) {
		t.Fatal(l)
	}
	first, _ := json.Marshal(g)
	second, _ := json.Marshal(discover(t, c, b, a))
	if string(first) != string(second) {
		t.Fatal("unstable graph")
	}
}

func TestCannotManufactureLoopThroughBadReturn(t *testing.T) {
	for name, edit := range map[string]func(a, b *Unit){
		"rtl":             func(a, b *Unit) { b.Blocks[0].Exit.Return.Long = true },
		"rti":             func(a, b *Unit) { b.Blocks[0].Exit.Return.Interrupt = true },
		"return width":    func(a, b *Unit) { b.Blocks[0].Last.X = 1 },
		"callee width":    func(a, b *Unit) { b.Key.M = 1; b.Blocks[0].Start.M = 1 },
		"different owner": func(a, b *Unit) { a.Blocks[0].Exit.Frame = ir.CallerFrame },
		"shuttle":         func(a, b *Unit) { b.Blocks[0].Exit.Return.OwnFrameWord = true },
		"hook":            func(a, b *Unit) { b.Boundary = "conditional_hook" },
		"opaque":          func(a, b *Unit) { a.Blocks[0].Exit.Opaque = true },
		"nonlocal resume": func(a, b *Unit) { a.Blocks[0].Exit.Edges[0].Target = -1 },
		"wrong resume":    func(a, b *Unit) { a.Blocks[1].Start.Address++; a.Blocks[0].Exit.Edges[0].PC++ },
		"wrong bank": func(a, b *Unit) {
			*a.Blocks[0].Exit.Call.Target += 1 << 16
			b.Key.Address += 1 << 16
			b.Blocks[0].Start = b.Key
		},
		"wrong source": func(a, b *Unit) { a.Blocks[0].Exit.Call.SourcePC = nil },
	} {
		t.Run(name, func(t *testing.T) {
			a, b := ring(), unit(ret(0x9000, false))
			edit(a, b)
			g := discover(t, a, b)
			if len(g.Loops) != 0 || g.Stats.Matched != 0 {
				t.Fatal(g.Stats)
			}
		})
	}
}

func TestReturnWidthIsTakenAtReturn(t *testing.T) {
	a, b := ring(), unit(ret(0x9000, false))
	b.Blocks[0].Last.M = 1
	alt := block(0x8103)
	alt.Start.M = 1
	a.Blocks = append(a.Blocks, alt)
	link(a, 0, 3, ir.FlowDispatch)
	link(a, 3, 0, ir.FlowJump)
	g := discover(t, a, b)
	if len(g.Loops) != 1 || !slices.Equal(g.Loops[0].Members, []int{0, 3}) || g.Nodes[0].Site.Resumes[0].Fragment != -1 {
		t.Fatal(g.Loops)
	}
}

func TestRecursiveFixedPoint(t *testing.T) {
	a := ring()
	b := unit(block(0x9000), call(0x9002, 0x9000, false), ret(0x9005, false))
	link(b, 0, 1, ir.FlowNext)
	link(b, 1, 2, ir.FlowResume)
	if g := discover(t, a, b); len(g.Loops) != 0 {
		t.Fatal("recursion without a base case returned")
	}
	link(b, 0, 2, ir.FlowTaken)
	g := discover(t, a, b)
	if len(g.Loops) != 1 || g.Loops[0].ExpandedBlocks != 5 || len(g.Fragments) != 1 || g.Fragments[0].Calls[0].Fragment != 0 {
		t.Fatal(g.Stats)
	}
}

func TestOpenTailDoesNotPushAnActivation(t *testing.T) {
	a, b, c := ring(), unit(block(0x9000)), unit(ret(0x9100, false))
	e := ir.FlowEdge{PC: 0x9100, Target: -1, Kind: ir.FlowDispatch}
	b.Blocks[0].Exit = ir.FlowExit{Opaque: true, Edges: []ir.FlowEdge{e, e, {PC: 0x9200, Target: -1, Kind: ir.FlowDispatch}}}
	if g := discover(t, a, b, c); len(g.Loops) != 0 {
		t.Fatal("unknown transfer treated as a jump table")
	}
	b.Blocks[0].IndexedTail = true
	g := discover(t, a, b, c)
	if len(g.Loops) != 1 || !slices.Equal(g.Nodes[3].Next, []int{4}) || len(g.Nodes[3].External) != 3 {
		t.Fatal(g.Stats)
	}
	f := g.Fragments[0]
	if len(f.Calls) != 0 || !slices.Equal(f.Returns, []int{4}) || !reflect.DeepEqual(f.Exits, []Exit{{3, -1, "indexed_tail"}}) {
		t.Fatal(f)
	}
	c.Blocks[0].Boundary = "hook"
	if g := discover(t, a, b, c); len(g.Loops) != 0 {
		t.Fatal("crossed an intercepted table target")
	}
}

func TestIndexedCallKeepsFallbackAndCannotProveOuterReturn(t *testing.T) {
	a := ring()
	b := unit(call(0x9000, 0, false), block(0x9003), ret(0x9005, false), block(0x9003))
	b.Blocks[3].Start.X = 1
	e := &b.Blocks[0].Exit
	e.Call.Indirect = true
	e.Call.Target = nil
	e.Call.TableBase = new(uint16)
	e.Opaque = true
	link(b, 0, 1, ir.FlowResume)
	link(b, 0, 3, ir.FlowDispatch)
	e.Edges = append(e.Edges, ir.FlowEdge{PC: 0x9100, Target: -1, Kind: ir.FlowDispatch})
	link(b, 1, 0, ir.FlowTaken)
	link(b, 1, 2, ir.FlowNext)
	g := discover(t, a, b, unit(ret(0x9100, false)))
	if len(g.Loops) != 1 || len(g.Fragments) != 0 || len(g.Nodes[3].External) != 1 {
		t.Fatal(g.Stats)
	}
	l := g.Loops[0]
	if len(l.Calls) != 0 || !reflect.DeepEqual(l.Guards, []Invoke{{3, -1, 4}}) || len(l.Exits) != 4 {
		t.Fatal(l)
	}
}

func TestNestedCyclesAndInvalidInput(t *testing.T) {
	a := unit(block(0x8100), block(0x8102), block(0x8104), block(0x8106))
	link(a, 0, 1, ir.FlowNext)
	link(a, 1, 2, ir.FlowNext)
	link(a, 2, 1, ir.FlowTaken)
	link(a, 2, 3, ir.FlowNext)
	link(a, 3, 0, ir.FlowJump)
	g := discover(t, a)
	if len(g.Loops) != 2 || !slices.Equal(g.Loops[1].Members, []int{1, 2}) {
		t.Fatal(g.Loops)
	}
	if _, err := Discover([]*Unit{a, a}); err == nil {
		t.Fatal("duplicate entry")
	}
	a.Blocks[0].Exit.Edges[0].Target = 90
	if _, err := Discover([]*Unit{a}); err == nil {
		t.Fatal("invalid target")
	}
}

// A long chain exercises both the bottom-up solution and top-down expansion.
// No local summary or call-depth budget may silently truncate it.
func TestLongMixedCallChain(t *testing.T) {
	const depth = 96
	chain := []*Unit{ring()}
	var pc uint32 = 0x9000
	for j := 0; j < depth; j++ {
		long := j%2 == 0
		next := pc + 0x10
		resume := pc + 3
		if long {
			next += 1 << 16
			resume++
		}
		u := unit(call(pc, next, long), ret(resume, j > 0 && !long))
		link(u, 0, 1, ir.FlowResume)
		chain = append(chain, u)
		pc = next
	}
	chain = append(chain, unit(ret(pc, false)))
	g := discover(t, chain...)
	if len(g.Loops) != 1 || len(g.Fragments) != depth+1 || g.Loops[0].ExpandedInstructions != 2*depth+3 {
		t.Fatal(g.Stats)
	}
	chain[depth/2].Blocks[0].Boundary = "configured_call_width"
	if broken := discover(t, chain...); len(broken.Loops) != 0 {
		t.Fatal("reached through a missing link")
	}
}

func TestBoundaryUsesGraphIDsWithoutChangingInput(t *testing.T) {
	a, b := ring(), unit(block(0x9000), ret(0x9002, false))
	link(b, 0, 1, ir.FlowNext)
	b.Blocks[0].Boundary = "hook"
	g := discover(t, a, b)
	if g.Nodes[3].External[0].Target != 4 || b.Blocks[0].Exit.Edges[0].Target != 1 {
		t.Fatal("mixed decoder and graph indices")
	}
}
