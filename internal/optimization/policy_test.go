package optimization

import (
	"flag"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestPresets(t *testing.T) {
	for _, tt := range []struct {
		level   string
		target  Target
		on, off []string
	}{
		{"", Target{}, nil, portable},
		{"O0", Target{}, nil, portable},
		{"O1", Target{}, portable, sharing},
		{"O2", Target{}, portable, []string{"graph-state", "region-state", "region-memory"}},
		{"O2", Target{Compact: true}, sharing, []string{"beam-polls", "region-exits", "graph-state"}},
		{"O2", Target{Compact: true, Shipping: true}, []string{"beam-polls", "region-addresses", "region-state", "region-lookups", "region-traversal", "region-memory", "graph-state"}, []string{"algorithm-loops", "algorithm-dispatch", "packed-runs"}},
		{"O3", Target{Compact: true, Shipping: true}, []string{"beam-polls", "region-memory", "algorithm-loops", "algorithm-fill", "algorithm-ir"}, []string{"algorithm-dispatch", "packed-runs"}},
		{"Os", Target{}, sharing, []string{"packed-runs", "algorithm-fill"}},
		{"Oz", Target{}, []string{"packed-runs"}, packing},
		{"Oz", Target{Shipping: true}, packing, []string{"graph-state", "algorithm-dispatch"}},
	} {
		p, err := Resolve(Request{Level: tt.level}, tt.target)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range tt.on {
			if !p.Enabled[k] {
				t.Errorf("%s %+v missing %s", tt.level, tt.target, k)
			}
		}
		for _, k := range tt.off {
			if p.Enabled[k] {
				t.Errorf("%s %+v unexpected %s", tt.level, tt.target, k)
			}
		}
	}
}

func TestPromotionLevels(t *testing.T) {
	for _, target := range []Target{{}, {Compact: true}, {Compact: true, Shipping: true, HasNativeExceptions: true}} {
		for _, level := range []string{"", "O0", "O1", "O2", "O3", "Os", "Oz"} {
			want := level == "O2" || level == "O3"
			p, err := Resolve(Request{Level: level}, target)
			if err != nil || p.Enabled["promote-state"] != want || p.Enabled["drop-unreached"] || p.Enabled["promote-check"] {
				t.Fatalf("%q on %+v: %v %+v", level, target, err, p)
			}
			for _, off := range []string{"no-promote-state", "no-outline-function-entry"} {
				p, err := Resolve(Request{Level: level, Overrides: []string{off}}, target)
				if err != nil || p.Enabled["promote-state"] {
					t.Fatalf("%q: %s did not disable promotion: %v", level, off, err)
				}
			}
		}
	}
}

func TestDependencyOverrides(t *testing.T) {
	target := Target{Compact: true, Shipping: true}
	for _, tt := range []struct {
		level              string
		overrides, on, off []string
	}{
		{"O3", []string{"no-region-lookups"}, []string{"graph-state"}, []string{"region-lookups", "region-memory", "algorithm-loops", "algorithm-fill"}},
		{"O2", []string{"algorithm-dispatch"}, []string{"algorithm-ir", "algorithm-loops", "algorithm-dispatch"}, []string{"algorithm-fill"}},
		{"O2", []string{"no-graph-state", "graph-state", "no-prune-proven-call-mx"}, []string{"graph-state"}, []string{"prune-proven-call-mx"}},
		{"O3", []string{"no-graph-state"}, []string{"region-memory"}, []string{"graph-state", "algorithm-loops", "algorithm-fill"}},
		{"Oz", []string{"no-packed-runs"}, sharing, packing},
		{"Os", []string{"callbacks"}, []string{"summaries", "calls", "direct-routes", "nested", "proofs", "shared-calls", "callbacks"}, nil},
	} {
		p, err := Resolve(Request{Level: tt.level, Overrides: tt.overrides}, target)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range tt.on {
			if !p.Enabled[name] {
				t.Fatalf("%v missing %s", tt.overrides, name)
			}
		}
		expanded, err := SemanticPasses(p.Semantic)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range tt.off {
			if p.Enabled[name] || slices.Contains(expanded, name) {
				t.Fatalf("%s resurrected by %v", name, tt.overrides)
			}
		}
	}
	for _, r := range []Request{{Level: "O9"}, {Overrides: []string{"not-valid"}}, {Overrides: []string{"region-memory", "no-region-lookups"}}} {
		if _, err := Resolve(r, target); err == nil {
			t.Errorf("accepted invalid request %+v", r)
		}
	}
	if _, err := Resolve(Request{Overrides: []string{"graph-state"}}, Target{}); err == nil {
		t.Error("explicit request silently ignored")
	}
}

func TestSemanticDependencyClosure(t *testing.T) {
	for k := range semantic {
		p, err := Resolve(Request{Overrides: []string{k}}, Target{Compact: true, Shipping: true})
		if err != nil {
			t.Fatal(err)
		}
		want, err := SemanticPasses(k)
		if err != nil || strings.Join(want, ",") != p.Semantic {
			t.Fatalf("closure for %s: %v, got %s", k, want, p.Semantic)
		}
	}
}

func TestGuestFlagsDoNotCaptureHostOptionsOrPaths(t *testing.T) {
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	host := fs.String("optimize", "", "")
	output := fs.String("funcs-out", "", "")
	var r Request
	Register(fs, &r)
	args := []string{"-O1", "-funcs-out", "-fno-graph-state", "-O2", "--optimize", "-O3", "-falgorithm-loops", "--f=no-region-memory", "--", "-O0"}
	copyArgs := slices.Clone(args)
	if err := Parse(fs, args); err == nil {
		t.Fatal("accepted unexpected positional")
	}
	if *host != "-O3" || *output != "-fno-graph-state" || r.Level != "O2" || !slices.Equal(r.Overrides, []string{"algorithm-loops", "no-region-memory"}) || fs.Arg(0) != "-O0" || !reflect.DeepEqual(copyArgs, args) {
		t.Fatalf("misparsed %v %v %q %q", args, r, *host, *output)
	}
	for _, arg := range []string{"-O4", "-funknown", "-fno-bogus"} {
		if Parse(fs, []string{arg}) == nil {
			t.Errorf("accepted %s", arg)
		}
	}
}

func TestEntryAndPackedDependencies(t *testing.T) {
	target := Target{Compact: true, Shipping: true, HasNativeExceptions: true}
	p, err := Resolve(Request{Level: "Oz", Overrides: []string{"no-outline-function-entry"}}, target)
	if err != nil || p.Enabled["share-ir-routines"] || p.Enabled["packed-flow"] || !p.Enabled["packed-narrow"] {
		t.Fatalf("unexpected prerequisites: %v %+v", err, p)
	}
	if _, err := Resolve(Request{Level: "Oz", Overrides: []string{"chains", "no-packed-flow"}}, target); err == nil {
		t.Fatal("packed chains re-enabled a disabled prerequisite")
	}
}

func TestSpeedSharingPolicy(t *testing.T) {
	target := Target{Compact: true, Shipping: true}
	for _, level := range []string{"O2", "O3"} {
		p, err := Resolve(Request{Level: level}, target)
		if err != nil || !p.Enabled["region-profit"] || !p.Enabled["share-region-bodies"] || p.Enabled["share-call-exits"] || p.Enabled["direct-routes"] {
			t.Fatalf("%s: %v %+v", level, err, p)
		}
		p, err = Resolve(Request{Level: level, Overrides: []string{"direct-routes", "no-region-profit"}}, target)
		if err != nil || p.Enabled["region-profit"] || !p.Enabled["share-region-bodies"] || !p.Enabled["share-call-exits"] || p.Enabled["calls"] {
			t.Fatalf("independent controls: %v %+v", err, p)
		}
		routed := target
		routed.Explicit = map[string]bool{"direct-routes": true}
		p, err = Resolve(Request{Level: level, Overrides: []string{"no-region-state", "no-share-call-exits"}}, routed)
		if err != nil || p.Enabled["region-profit"] || p.Enabled["share-region-bodies"] || p.Enabled["share-call-exits"] || !p.Enabled["graph-state"] || !p.Enabled["direct-routes"] {
			t.Fatalf("did not respect disabled pass: %v %+v", err, p)
		}
		p, err = Resolve(Request{Level: level}, routed)
		if err != nil || !p.Enabled["share-call-exits"] {
			t.Fatalf("missing exit sharing on existing direct routes: %v %+v", err, p)
		}
	}
	for _, level := range []string{"", "O0", "O1", "Os", "Oz"} {
		p, err := Resolve(Request{Level: level}, target)
		if err != nil || p.Enabled["region-profit"] || p.Enabled["share-region-bodies"] || p.Enabled["share-call-exits"] {
			t.Fatalf("changed %q: %v %+v", level, err, p)
		}
	}
}

func TestNativeRelocatedRequiresPackedRuns(t *testing.T) {
	_, err := Resolve(Request{Overrides: []string{"native-relocated-loops"}}, Target{Compact: true})
	if err == nil {
		t.Fatal("enabled without packing")
	}
	for _, overrides := range [][]string{{"native-relocated-loops", "packed-runs"}, {"packed-runs", "native-relocated-loops"}} {
		p, err := Resolve(Request{Overrides: overrides}, Target{Compact: true})
		if err != nil || !p.Enabled["native-relocated-loops"] {
			t.Fatalf("plan %+v err %v", p, err)
		}
	}
}

func TestPromotionSpecializationLevels(t *testing.T) {
	for _, target := range []Target{{}, {Compact: true}, {Compact: true, Shipping: true}} {
		for _, level := range []string{"", "O0", "O1", "O2", "O3", "Os", "Oz"} {
			speed := level == "O2" || level == "O3"
			for _, off := range []string{"", "promote-state", "outline-function-entry", "promote-leaves", "promote-records", "promote-dispatch", "promote-loop-records", "promote-returns"} {
				req := Request{Level: level}
				if off != "" {
					req.Overrides = []string{"no-" + off}
				}
				plan, err := Resolve(req, target)
				if err != nil {
					t.Fatal(err)
				}
				for _, pass := range []string{"promote-leaves", "promote-records", "promote-dispatch", "promote-returns", "promote-loop-records"} {
					want := speed && off != "promote-state" && off != "outline-function-entry" && off != pass
					if pass == "promote-returns" {
						want = want && level == "O3"
					}
					if pass == "promote-loop-records" {
						want = want && off != "promote-records" && off != "promote-leaves"
					}
					if plan.Enabled[pass] != want {
						t.Fatalf("%s %+v -fno-%s %s want %t", level, target, off, pass, want)
					}
				}
			}
		}
	}
	if _, err := Resolve(Request{Level: "O2", Overrides: []string{"no-promote-records", "promote-loop-records"}}, Target{}); err == nil {
		t.Fatal("explicit loop specialization ignored disabled prerequisite")
	}
}
