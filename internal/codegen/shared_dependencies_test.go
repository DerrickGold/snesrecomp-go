package codegen

import (
	"crypto/sha256"
	"encoding/json"
	"testing"
)

func sharedDependenciesJSON(t *testing.T, c *CompactCatalog) string {
	t.Helper()
	data, err := json.Marshal(c.OptimizationReport("source", nil))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	return string(fields["shared_helper_dependencies"])
}

func TestSharedHelperDependencies(t *testing.T) {
	c := NewCompactCatalog()
	add := func(name string, deps ...string) {
		c.defineHelper(name, "void", "void", "", "", deps...)
	}
	add("gate")
	add("once")
	add("adapter", "gate")
	add("region", "adapter", "gate", "missing")
	add("callback", "adapter", "adapter", "once", "once", "missing")
	add("unused", "gate", "once")
	roots := map[string]bool{"region": true, "callback": true}

	hash := func() [32]byte {
		h, src := c.Sources(roots)
		return sha256.Sum256([]byte(h + "\x00" + src))
	}
	before := hash()
	c.Effectiveness = &Effectiveness{}
	if hash() != before {
		t.Fatal("enabling reporting changed compact output")
	}
	// The adapter itself survives transitively. Its dependency on gate
	// does not imply a direct dependency from callback to gate.
	const want = `{"adapter":["callback","region"],"gate":["adapter","region"]}`
	for range 2 {
		if got := sharedDependenciesJSON(t, c); got != want {
			t.Fatalf("shared dependencies = %s, want %s", got, want)
		}
		if hash() != before {
			t.Fatal("collecting dependencies changed compact output")
		}
	}
}

func TestSharedHelperDependenciesRequireSurvivors(t *testing.T) {
	c := NewCompactCatalog()
	c.Effectiveness = &Effectiveness{}
	c.defineHelper("gate", "void", "void", "", "")
	for _, name := range []string{"a", "b"} {
		c.defineHelper(name, "void", "void", "", "", "gate")
	}
	for _, emitted := range []map[string]bool{
		nil, {},
		{"a": true, "b": true, "gate": false},
		{"a": true, "b": false, "gate": true},
	} {
		c.Effectiveness.emitted = emitted
		if got := sharedDependenciesJSON(t, c); got != "" {
			t.Fatalf("unexpected dependencies for %v: %s", emitted, got)
		}
	}
}
