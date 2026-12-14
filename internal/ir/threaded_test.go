package ir

import (
	"reflect"
	"slices"
	"testing"
)

func TestThreadedPlan(t *testing.T) {
	key := func(pc uint32) HandlerKey { return HandlerKey{Address: pc} }
	a, b, c, overlap := key(0x8000), key(0x8040), key(0x8080), key(0x8090)
	s := key(0x8010)
	r := map[HandlerKey]*ThreadedRoutine{}
	for _, k := range []HandlerKey{a, b, c, overlap} {
		r[k] = &ThreadedRoutine{Labels: []HandlerKey{k}}
	}
	r[a].Sites = []HandlerKey{s}
	r[a].Labels = append(r[a].Labels, s)
	r[overlap].Labels = append(r[overlap].Labels, s)
	bad := b
	bad.M = 1
	r[bad] = &ThreadedRoutine{Labels: []HandlerKey{bad}}
	links := []HandlerLink{
		{a, s, b, 0x9000, 0x9002}, {a, s, c, 0x9050, 0x9052}, {a, s, c, 0x9056, 0x9058},
		{a, s, overlap, 0, 2}, {a, s, bad, 0, 2}, {a, s, key(0x8500), 0, 2}, {a, b, c, 0, 2},
	}
	p := PlanThreadedRegions(r, links)
	if len(p) != 3 || !slices.Equal(p[a].Guards[s], []HandlerKey{c, b}) {
		t.Fatalf("bad continuations %+v", p)
	}
	slices.Reverse(links)
	if !reflect.DeepEqual(p, PlanThreadedRegions(r, links)) {
		t.Fatal("order-dependent guards")
	}
}

func TestThreadedRegionLimits(t *testing.T) {
	r := map[HandlerKey]*ThreadedRoutine{}
	var links []HandlerLink
	for i := 0; i < maxThreadedHandlers*3; i++ {
		a := HandlerKey{Address: 0x8000 + uint32(i)}
		r[a] = &ThreadedRoutine{Labels: []HandlerKey{a}, Sites: []HandlerKey{a}}
		for d := 1; d <= 5; d++ {
			b := a
			b.Address += uint32(d)
			links = append(links, HandlerLink{Handler: a, Site: a, Target: b, Next: 2})
		}
	}
	p := PlanThreadedRegions(r, links)
	if len(p) != len(r) {
		t.Fatalf("covered %d of %d", len(p), len(r))
	}
	for k, v := range p {
		if v.Selector >= maxThreadedHandlers || len(v.Guards[k]) > maxThreadedGuards {
			t.Fatal("budget exceeded")
		}
		for _, target := range v.Guards[k] {
			if p[target].Owner != v.Owner {
				t.Fatal("external label")
			}
		}
	}
}
