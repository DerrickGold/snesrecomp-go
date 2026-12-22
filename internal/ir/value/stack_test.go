package value

import (
	"math/rand"
	"slices"
	"testing"
)

// Run random pushes and pulls of both widths next to a real stack. Every
// path keeps its own copy, as joins and branches do in the analyses.
func TestStackFollowsTheGuest(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	type path struct {
		facts Stack
		bytes []byte
	}
	paths := []path{{}}
	for range 200000 {
		p := paths[r.Intn(len(paths))]
		p.bytes = slices.Clone(p.bytes)
		width := 1 + r.Intn(2)
		if r.Intn(2) == 0 {
			v := uint32(r.Intn(0x10000)) & Mask(width)
			n := Exactly(v)
			switch r.Intn(3) {
			case 0:
				n = Below(width)
			case 1:
				n = Bounds{Min: v - min(v, 3), Max: min(v+9, Mask(width))}
			}
			if width == 2 {
				p.bytes = append(p.bytes, byte(v>>8))
			}
			p.bytes = append(p.bytes, byte(v))
			p.facts = p.facts.Push(n, width)
		} else {
			if len(p.bytes) < width {
				continue
			}
			v := uint32(0)
			for _, b := range p.bytes[len(p.bytes)-width:] {
				v = v<<8 | uint32(b)
			}
			known, constant := p.facts.Constant(width)
			rest, n := p.facts.Pull(width)
			if !n.Contains(v) || constant && known != v || constant && !n.Known() {
				t.Fatalf("pulled %x from %+v as %+v, constant %x %v", v, p.facts, n, known, constant)
			}
			p.facts, p.bytes = rest, p.bytes[:len(p.bytes)-width]
		}
		for i, n := range p.facts {
			if at := len(p.bytes) - len(p.facts) + i; at < 0 || !n.Contains(uint32(p.bytes[at])) {
				t.Fatalf("byte %d of %x is outside %+v", i, p.bytes, p.facts)
			}
		}
		if len(paths) < 64 {
			paths = append(paths, p)
		} else {
			paths[r.Intn(len(paths))] = p
		}
	}
}

func TestStackJoinsAndHalves(t *testing.T) {
	a := Stack(nil).Push(Exactly(0x1234), 2)
	if v, ok := a.Constant(2); !ok || v != 0x1234 {
		t.Fatalf("%x %v", v, ok)
	}
	// A byte pull of a pushed word returns its low half.
	rest, low := a.Pull(1)
	if low != Exactly(0x34) || len(rest) != 1 || rest[0] != Exactly(0x12) {
		t.Fatalf("%+v and %+v", rest, low)
	}
	// Another path that reuses the prefix must not rewrite this one.
	b := rest.Push(Exactly(0x99), 1)
	if v, _ := a.Constant(2); v != 0x1234 {
		t.Fatalf("a shared prefix changed to %x", v)
	}
	if v, _ := b.Constant(2); v != 0x1299 {
		t.Fatalf("%x", v)
	}
	// Two addresses that share one half do not combine into a third one.
	if a.Join(b) != nil || a.Join(rest) != nil || a.Join(nil) != nil {
		t.Fatal("joined stacks that disagree")
	}
	if !slices.Equal(a.Join(Stack(nil).Push(Exactly(0x1234), 2)), a) {
		t.Fatal("lost equal stacks")
	}
	if rest, v := rest.Pull(2); rest != nil || v != Below(2) {
		t.Fatalf("pulled a byte of the caller as %+v", v)
	}
	if _, ok := Stack(nil).Push(Below(2), 2).Constant(1); ok {
		t.Fatal("an unknown byte is no constant")
	}
}

// A width that is not known moves an unknown number of bytes.
func TestStackOfUnknownWidth(t *testing.T) {
	s := Stack(nil).Push(Exactly(0x1234), 2)
	for _, width := range []int{0, 3, -1} {
		if rest, v := s.Pull(width); rest != nil || v != Below(2) {
			t.Fatalf("pulled %d bytes as %+v, left %+v", width, v, rest)
		}
		if s.Push(Exactly(1), width) != nil {
			t.Fatalf("kept the stack below a push of %d bytes", width)
		}
		if _, ok := s.Constant(width); ok {
			t.Fatalf("read %d bytes as a constant", width)
		}
	}
}
