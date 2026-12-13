package ir

import (
	"reflect"
	"testing"
)

func TestSharedContinuationShape(t *testing.T) {
	path := func(f RoutineFlow) SharedContinuation {
		paths := f.SharedContinuations()
		if len(paths) != 1 {
			t.Fatalf("expected one path, got %d", len(paths))
		}
		return paths[0]
	}
	base := path(decisionFixture(1, 0))
	if !reflect.DeepEqual(base.Exits, []int{3, 2}) {
		t.Fatalf("exit order %v", base.Exits)
	}
	if len(base.Region.Blocks[1].Guards) != 1 {
		t.Fatal("alternate entry lost its address guard")
	}
	if base.Key != path(decisionFixture(1, 1)).Key {
		t.Fatal("unobserved index mode prevented sharing")
	}
	if base.Key == path(decisionFixture(0, 0)).Key {
		t.Fatal("data width was ignored")
	}
	f := decisionFixture(1, 0)
	for j := range f.Blocks {
		f.Blocks[j].PC += 0x1000
		for k := range f.Blocks[j].Exit.Edges {
			f.Blocks[j].Exit.Edges[k].PC += 0x1000
		}
	}
	if base.Key != path(f).Key {
		t.Fatal("PC leaked into the signature")
	}
	f.Blocks[1].Instructions[1][0] = ConstI{Value: 34, Width: 1, Out: Value{1}}
	if base.Key == path(f).Key {
		t.Fatal("different immediate merged")
	}
	f = decisionFixture(1, 0)
	f.Blocks[1].Instructions[2][0] = CondBranch{Flag: C, TakeIf: 0}
	if base.Key == path(f).Key {
		t.Fatal("inverted predicate merged")
	}
	f = decisionFixture(1, 0)
	f.Blocks[1].Exit.Edges[0] = FlowEdge{Target: 3, PC: f.Blocks[3].PC, M: 1, Kind: FlowNext}
	if len(f.SharedContinuations()) != 0 {
		t.Fatal("a repeated target is only one exit")
	}
	f = decisionFixture(1, 0)
	f.Blocks[1].Exit.Edges[1].PC++
	if len(f.SharedContinuations()) != 0 {
		t.Fatal("incorrect continuation address")
	}
	f = decisionFixture(1, 0)
	f.Blocks[1].Exit.Opaque = true
	if len(f.SharedContinuations()) != 0 {
		t.Fatal("opaque exit")
	}
}

func TestSharedContinuationImplicitWidth(t *testing.T) {
	for _, op := range []Op{IncReg{X, 1}, Transfer{A, Y}, WriteReg{Reg: X, Src: Value{1}}} {
		var keys [2]string
		for x := range uint8(2) {
			f := decisionFixture(1, x)
			f.Blocks[1].Instructions[1] = []Op{ConstI{Value: 5, Width: 1, Out: Value{1}}, op}
			p := f.SharedContinuations()
			if len(p) != 1 {
				t.Fatalf("lost path for %T", op)
			}
			keys[x] = p[0].Key
		}
		if keys[0] == keys[1] {
			t.Fatalf("%T lost its index width", op)
		}
	}
}
