package optimization

import (
	"reflect"
	"testing"
)

func TestSemanticOverridePermutations(t *testing.T) {
	flags := []string{"region-countdown", "region-stack", "region-multi-exit", "predicate-ir", "search-logic"}
	resolve := func(overrides ...string) Plan {
		p, err := Resolve(Request{Level: "O2", Profile: "shipping", Overrides: overrides}, Target{Compact: true, Shipping: true})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	want := resolve(flags...)
	for _, f := range flags {
		if !want.Enabled[f] {
			t.Fatal(f)
		}
	}
	n := 0
	var visit func(int)
	visit = func(i int) {
		if i == len(flags) {
			n++
			if got := resolve(flags...); !reflect.DeepEqual(got.Enabled, want.Enabled) {
				t.Fatalf("order-dependent pass set %v", flags)
			}
			return
		}
		for j := i; j < len(flags); j++ {
			flags[i], flags[j] = flags[j], flags[i]
			visit(i + 1)
			flags[i], flags[j] = flags[j], flags[i]
		}
	}
	visit(0)
	if n != 120 {
		t.Fatal(n)
	}
	if resolve("region-stack", "no-region-stack").Enabled["region-stack"] || !resolve("no-region-stack", "region-stack").Enabled["region-stack"] {
		t.Fatal("last override should win for one name")
	}
	for _, args := range [][]string{{"no-region-memory", "region-countdown"}, {"region-countdown", "no-region-memory"}} {
		if _, err := Resolve(Request{Level: "O2", Profile: "shipping", Overrides: args}, Target{Compact: true, Shipping: true}); err == nil || err.Error() != "-fregion-countdown requires region-memory" {
			t.Fatalf("disabled prerequisite ignored %v", args)
		}
	}
}
