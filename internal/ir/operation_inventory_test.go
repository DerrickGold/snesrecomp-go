package ir_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Op is an alias for any. Check the foundational declarations and the
// fallback emitter so a new synthetic operation needs a real producer case.
// A type assertion documents interest only. It can reject an op on purpose.
func consumers(t *testing.T, observed map[string][]result) map[string]map[string]bool {
	t.Helper()
	core := map[string]bool{}
	explicit := map[string]map[string]bool{}
	structs := map[string]bool{}
	for _, pkg := range []string{"ir", "lowering", "codegen", "emitter", "regen"} {
		files, err := filepath.Glob("../" + pkg + "/*.go")
		if err != nil || len(files) == 0 {
			t.Fatalf("looking up %s: %v", pkg, err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			root, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			for _, decl := range root.Decls {
				if g, ok := decl.(*ast.GenDecl); ok && g.Tok == token.TYPE && pkg == "ir" {
					for _, spec := range g.Specs {
						typ := spec.(*ast.TypeSpec)
						if _, ok := typ.Type.(*ast.StructType); !ok {
							continue
						}
						name := typ.Name.Name
						structs[name] = true
						if filepath.Base(file) == "ir.go" && name != "SegRef" && name != "Value" && name != "Block" {
							core[name] = true
						}
					}
				}
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				key := pkg + "/" + filepath.Base(file) + " " + fn.Name.Name
				note := func(expr ast.Expr) {
					name := ""
					switch x := expr.(type) {
					case *ast.Ident:
						if pkg == "ir" {
							name = x.Name
						}
					case *ast.SelectorExpr:
						if id, ok := x.X.(*ast.Ident); ok && id.Name == "ir" {
							name = x.Sel.Name
						}
					}
					if name == "" {
						return
					}
					if explicit[key] == nil {
						explicit[key] = map[string]bool{}
					}
					explicit[key][name] = true
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.TypeSwitchStmt:
						for _, clause := range x.Body.List {
							for _, expr := range clause.(*ast.CaseClause).List {
								note(expr)
							}
						}
					case *ast.TypeAssertExpr:
						note(x.Type)
					}
					return true
				})
			}
		}
	}
	emit := explicit["codegen/emitter.go EmitOperation"]
	if len(emit) == 0 {
		t.Fatal("review operation entry point")
	}
	// Every concrete type in an IR type switch must be classified. Metadata
	// assertions are filtered out here, independently of the case snapshots.
	for fn, types := range explicit {
		for name := range types {
			if !structs[name] {
				delete(types, name)
				continue
			}
			if !emit[name] {
				t.Errorf("unclassified IR type %s in %s", name, fn)
			}
		}
		if len(types) == 0 {
			delete(explicit, fn)
		}
	}
	for name := range core {
		if !emit[name] {
			t.Errorf("missing generic emitter for %s", name)
		}
	}
	for name := range observed {
		if !emit[name] {
			t.Errorf("unrecognized fixture operation %s", name)
		}
	}
	for name := range emit {
		if len(observed[name]) == 0 {
			t.Errorf("add an instruction fixture for %s", name)
		}
	}
	return explicit
}

func snapshot(t *testing.T, rows []result) {
	t.Helper()
	byOp := map[string][]result{}
	byCase := map[string][]result{}
	for _, r := range rows {
		for _, name := range slices.Compact(slices.Sorted(strings.SplitSeq(r.ops, "+"))) {
			byOp[name] = append(byOp[name], r)
		}
		key, _, _ := strings.Cut(r.key[:strings.LastIndex(r.key, " M")], "/")
		byCase[key] = append(byCase[key], r)
	}
	refs := consumers(t, byOp)
	var out strings.Builder
	fmt.Fprintf(&out, "# %d forms, %d operation types, %d functions with explicit IR type checks\n", len(rows), len(byOp), len(refs))
	fmt.Fprintln(&out, "# See docs/IR_OPERATION_AUDIT.md for the probes, operands and limitations.")
	fmt.Fprintln(&out, "# All (+), some (~), or no (-) sampled instruction forms containing the operation.")
	fmt.Fprintf(&out, "%-25s %5s  %s\n", "Operation", "Forms", columns)
	for _, k := range slices.Sorted(maps.Keys(byOp)) {
		set := byOp[k]
		summary := []byte(columns)
		for i := range summary {
			pass := 0
			for _, v := range set {
				if v.bits[i] != '-' {
					pass++
				}
			}
			switch pass {
			case 0:
				summary[i] = '-'
			case len(set):
				summary[i] = '+'
			default:
				summary[i] = '~'
			}
		}
		fmt.Fprintf(&out, "%-25s %5d  %s\n", k, len(set), summary)
	}
	fmt.Fprintln(&out, "\n# Adjacent opcode sweep. Loss counts are separate for each consumer.")
	out.WriteString(compositionAudit(t))
	fmt.Fprintf(&out, "\n# %s   Each signature lists the M/X and operand combinations it covers.\n", columns)
	for _, key := range slices.Sorted(maps.Keys(byCase)) {
		group := byCase[key]
		masks := map[string][]string{}
		for _, r := range group {
			where := strings.TrimSpace(strings.TrimPrefix(r.key, key))
			signature := r.bits + "  " + r.ops
			masks[signature] = append(masks[signature], where)
		}
		for _, sig := range slices.Sorted(maps.Keys(masks)) {
			coverage := "all"
			if len(masks) > 1 {
				coverage = strings.Join(masks[sig], ", ")
			}
			fmt.Fprintf(&out, "%-26s %s  [%s]\n", key, sig, coverage)
		}
	}
	fmt.Fprintln(&out, "\n# Explicit type switches and assertions. Includes rejection branches. Excludes delegated checks.")
	for _, fn := range slices.Sorted(maps.Keys(refs)) {
		fmt.Fprintln(&out, fn, "=", strings.Join(slices.Sorted(maps.Keys(refs[fn])), " "))
	}
	const file = "testdata/operation_coverage.txt"
	if t.Failed() {
		return
	}
	if os.Getenv("SNESRECOMP_UPDATE_IR_COVERAGE") == "1" {
		if err := os.MkdirAll("testdata", 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(out.String()), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	actual, expected := strings.Split(out.String(), "\n"), strings.Split(string(want), "\n")
	if !slices.Equal(actual, expected) {
		i := 0
		for i < min(len(actual), len(expected)) && actual[i] == expected[i] {
			i++
		}
		t.Fatalf("IR coverage changed at line %d. Review docs/IR_OPERATION_AUDIT.md before updating.\nold %q\nnew %q", i+1, expected[i:min(i+1, len(expected))], actual[i:min(i+1, len(actual))])
	}
	t.Logf("%d operation types, %d explicit consumers", len(byOp), len(refs))
}
