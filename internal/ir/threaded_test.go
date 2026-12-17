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

func TestThreadedOperandStepBudget(t *testing.T) {
	// Three guard slots. Prefer the recurrent two-word handler to a
	// single next-word link. Equal support favors the shorter step.
	key := func(pc uint32) HandlerKey { return HandlerKey{Address: pc} }
	a, b, c, d, e, f := key(0x8100), key(0x8200), key(0x8300), key(0x8400), key(0x8500), key(0x8600)
	r := map[HandlerKey]*ThreadedRoutine{}
	for _, k := range []HandlerKey{a, b, c, d, e, f} {
		r[k] = &ThreadedRoutine{Labels: []HandlerKey{k}}
	}
	r[a].Sites = []HandlerKey{a}
	var links []HandlerLink
	add := func(k HandlerKey, step uint16, count int) {
		for i := 0; i < count; i++ {
			pos := uint16(0x9000 + len(links)*8)
			links = append(links, HandlerLink{a, a, k, pos, pos + step})
		}
	}
	add(b, 2, 1)
	add(c, 4, 3)
	add(d, 2, 3)
	add(e, 4, 4)
	add(f, 6, 5)
	p := PlanThreadedRegions(r, links)
	if p[a] == nil || !slices.Equal(p[a].Guards[a], []HandlerKey{e, d, c}) {
		t.Fatalf("unexpected guard priority %+v", p[a])
	}
	slices.Reverse(links)
	if !reflect.DeepEqual(p, PlanThreadedRegions(r, links)) {
		t.Fatal("order-dependent guard budget")
	}
}

// Two frequently used lists fill separate regions. One occurrence of
// the first list ends in a one-word jump to the second, where a callback
// advances over an operand. Neither half should displace the other.
func TestThreadedChainJoin(t *testing.T) {
	const split = maxThreadedHandlers
	key := func(i int) HandlerKey { return HandlerKey{Address: 0x8000 + uint32(i)} }
	for _, tc := range []struct {
		name                     string
		cursorDelta              int
		overlap, tooLarge, extra bool
		join                     bool
	}{
		{name: "meets an outgoing guard", join: true},
		{name: "meets an incoming guard", cursorDelta: -2, join: true},
		{name: "different list positions", cursorDelta: 2},
		{name: "overlapping decoded tails", overlap: true},
		{name: "block limit", tooLarge: true},
		{name: "handler limit", extra: true, join: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routines := map[HandlerKey]*ThreadedRoutine{}
			var links []HandlerLink
			for i := 0; i < 2*split; i++ {
				k := key(i)
				routines[k] = &ThreadedRoutine{Labels: []HandlerKey{k}, Sites: []HandlerKey{k}}
				if i%split == split-1 {
					continue
				}
				for _, base := range []uint16{0x9000, 0x9200} {
					pos := base + uint16(i*4)
					links = append(links, HandlerLink{k, k, key(i + 1), pos, pos + 4})
				}
			}
			from, to := key(split-1), key(split)
			pos := uint16(0x9000 + split*4 + tc.cursorDelta)
			links = append(links, HandlerLink{from, from, to, pos - 2, pos})
			if tc.overlap {
				routines[from].Labels = append(routines[from].Labels, key(split+1))
			}
			if tc.tooLarge {
				for i := 0; i <= maxThreadedBlocks-2*split; i++ {
					routines[from].Labels = append(routines[from].Labels, key(0x100+i))
				}
			}
			if tc.extra {
				k := key(2 * split)
				routines[k] = &ThreadedRoutine{Labels: []HandlerKey{k}, Sites: []HandlerKey{k}}
				links = append(links, HandlerLink{k, k, key(0), 0x8ffc, 0x9000})
			}
			plans := PlanThreadedRegions(routines, links)
			if plans[from] == nil || plans[to] == nil || (plans[from].Owner == plans[to].Owner) != tc.join ||
				slices.Contains(plans[from].Guards[from], to) != tc.join {
				t.Fatalf("unexpected chain owners or guards: %+v and %+v", plans[from], plans[to])
			}
			if plans[key(2*split)] != nil {
				t.Fatal("exceeded combined handler budget")
			}
			for i := 0; i < 2*split; i++ {
				k := key(i)
				p := plans[k]
				want := i % split
				if tc.join {
					want = i
				}
				if p == nil || p.Selector != want {
					t.Fatalf("invalid selector for %d: %+v", i, p)
				}
				if i%split != split-1 && !slices.Equal(p.Guards[k], []HandlerKey{key(i + 1)}) {
					t.Fatalf("displaced a preferred link at %d: %+v", i, p.Guards)
				}
			}
			slices.Reverse(links)
			if !reflect.DeepEqual(plans, PlanThreadedRegions(routines, links)) {
				t.Fatal("order-dependent chain selection")
			}
		})
	}
}
