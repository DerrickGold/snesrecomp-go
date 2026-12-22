package main

import (
	"bytes"
	"encoding/csv"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

func TestAudit(t *testing.T) {
	inventory := func(passes bool) [][]string {
		t.Helper()
		var out bytes.Buffer
		if err := run("../..", passes, false, &out); err != nil {
			t.Fatal(err)
		}
		rows, err := csv.NewReader(&out).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		return rows[1:]
	}
	var names []string
	for _, r := range inventory(true) {
		names = append(names, r[0])
		if r[3] == "" {
			t.Errorf("unmapped option %q", r[0])
		}
		if r[0] == "semantic-rounds" && (r[2] != "" || !strings.Contains(r[1], "fusion")) {
			t.Fatal(r)
		}
	}
	if !slices.Equal(names, optimization.PassNames()) {
		t.Fatal("pass inventory drift")
	}
	var load, register bool
	for _, r := range inventory(false) {
		if r[0] == "ir/instruction_facts.go" && r[1] == "LoadFacts" {
			load = strings.Contains(r[3], "WriteReg")
		}
		if r[0] == "emitter/return_word.go" && r[1] == "findReturnWordShuttle" {
			register = strings.Contains(r[5], "ReturnWordRegister") && r[4] == ""
		}
	}
	if !load || !register {
		t.Fatal("missing direct or shared evidence")
	}
}

// An operation can be declared in any file of package ir, and a generic
// helper can make the type assertion for its caller. Both count as direct
// checks. The core scope keeps the earlier, narrower reading.
func TestOperationsAcrossFilesAndGenericHelpers(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		"ir/ir.go": `package ir
type Op = any
type Value struct{ ID int }
type Read struct{ Out Value }
type Return struct{}
`,
		"ir/fused.go": `package ir
type Fused struct{ Count int }
type Summary struct{ Reads int }
type Pair[T any] struct{ A, B T }
`,
		"codegen/emitter.go": `package codegen
import "example/internal/ir"
func EmitOperation(op ir.Op) int {
	switch op.(type) {
	case ir.Read, ir.Return:
		return 1
	case ir.Fused:
		return 2
	}
	return 0
}
`,
		"regions/patterns.go": `package regions
import "example/internal/ir"
func single[T any](ins []ir.Op) (T, bool) {
	var zero T
	if len(ins) != 1 {
		return zero, false
	}
	op, ok := ins[0].(T)
	return op, ok
}
func both[A, B any](ins []ir.Op) bool { return len(ins) == 2 }
func tail(ins []ir.Op) bool {
	_, ok := single[ir.Return](ins)
	return ok
}
func fused(ins []ir.Op) bool {
	if _, ok := ins[0].(ir.Fused); ok {
		return true
	}
	_, ok := ins[0].(ir.Summary)
	return ok || both[ir.Read, ir.Fused](ins)
}
func table(m map[string]int, names []string) int { return m[names[0]] }
`,
	} {
		path := filepath.Join(root, "internal", filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	checks := func(core bool) map[string]string {
		var out bytes.Buffer
		if err := run(root, false, core, &out); err != nil {
			t.Fatal(err)
		}
		rows, err := csv.NewReader(&out).ReadAll()
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]string{}
		for _, r := range rows[1:] {
			found[r[0]+"#"+r[1]] = r[3]
		}
		return found
	}
	// Summary is a struct of package ir that no emitter case names.
	want := map[string]string{
		"codegen/emitter.go#EmitOperation": "Fused Read Return",
		"regions/patterns.go#tail":         "Return",
		"regions/patterns.go#fused":        "Fused Read",
	}
	if got := checks(false); len(got) != len(want) {
		t.Fatalf("%v", got)
	} else {
		for key, ops := range want {
			if got[key] != ops {
				t.Errorf("%s checks %q, want %q", key, got[key], ops)
			}
		}
	}
	core := checks(true)
	if len(core) != 1 || core["codegen/emitter.go#EmitOperation"] != "Read Return" {
		t.Fatalf("core scope: %v", core)
	}
}
