// Command semanticaudit inventories explicit matcher evidence and pass gates.
// Enumerate evidence, not a guessed percentage of migrated optimizations.
package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

type set map[string]bool

func (s set) names() string { return strings.Join(slices.Sorted(maps.Keys(s)), " ") }
func ident(x ast.Expr) string {
	switch v := x.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.StarExpr:
		return ident(v.X)
	case *ast.SelectorExpr:
		return ident(v.X) + "." + v.Sel.Name
	case *ast.IndexExpr:
		return ident(v.X)
	}
	return ""
}
func main() {
	passes := flag.Bool("passes", false, "list compiler pass prerequisites, profiles and direct option references")
	root := flag.String("root", ".", "compiler source tree to inspect")
	core := flag.Bool("core", false, "count only the operations declared in ir/ir.go and ignore generic helpers, as the reports before phase 17 did")
	flag.Parse()
	if flag.NArg() != 0 {
		log.Fatal("unexpected arguments")
	}
	if err := run(*root, *passes, *core, os.Stdout); err != nil {
		log.Fatal(err)
	}
}

// structs lists the struct types a file declares at its top level.
func structs(f *ast.File) set {
	out := set{}
	for _, decl := range f.Decls {
		g, ok := decl.(*ast.GenDecl)
		if !ok || g.Tok != token.TYPE {
			continue
		}
		for _, spec := range g.Specs {
			if t := spec.(*ast.TypeSpec); t.TypeParams == nil {
				if _, ok := t.Type.(*ast.StructType); ok {
					out[t.Name.Name] = true
				}
			}
		}
	}
	return out
}

// emitted lists the types the generic emitter dispatches on. Every operation
// has a case there, wherever in package ir it is declared.
func emitted(f *ast.File) set {
	out := set{}
	if f == nil {
		return out
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "EmitOperation" || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CaseClause); ok {
				for _, t := range c.List {
					out[strings.TrimPrefix(ident(t), "ir.")] = true
				}
			}
			return true
		})
	}
	return out
}

// run writes one of the two inventories. With core set it reproduces the
// narrower scope of the earlier reports, so that their counts stay comparable.
func run(source string, passes, core bool, out io.Writer) error {
	root := filepath.Join(source, "internal")
	files := token.NewFileSet()
	objects := map[string]*ast.File{}
	ops, declared := set{}, set{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if d.Name() == "testdata" {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(files, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		objects[rel] = f
		if rel == "ir/ir.go" {
			ast.Inspect(f, func(n ast.Node) bool {
				if t, ok := n.(*ast.TypeSpec); ok {
					if _, ok := t.Type.(*ast.StructType); ok && !slices.Contains([]string{"Value", "Block", "SegRef"}, t.Name.Name) {
						ops[t.Name.Name] = true
					}
				}
				return true
			})
		}
		if filepath.Dir(rel) == "ir" {
			maps.Copy(declared, structs(f))
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Composed and bound operations are declared next to the passes that
	// make them. The emitter's dispatch tells them from ordinary structs.
	if !core {
		for name := range emitted(objects["codegen/emitter.go"]) {
			if declared[name] {
				ops[name] = true
			}
		}
	}
	if !ops["Read"] {
		return fmt.Errorf("no typed IR declarations under %s", root)
	}
	audit := csv.NewWriter(out)
	refs := map[string]set{}
	bindings := options(objects["codegen/semantic.go"])
	// Use the declarations in the inspected tree, including newly added
	// queries. A direct IR call is evidence for review, not proof of reuse.
	queries := set{}
	for path, f := range objects {
		if filepath.Dir(path) != "ir" {
			continue
		}
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil {
				queries[fn.Name.Name] = true
			}
		}
	}
	if !passes {
		audit.Write([]string{"source", "function", "line", "operation_checks", "decoded_fields", "ir_calls", "pass_options", "other_checks"})
	}
	for _, path := range slices.Sorted(maps.Keys(objects)) {
		f := objects[path]
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := fn.Name.Name
			if fn.Recv != nil {
				name = ident(fn.Recv.List[0].Type) + "." + name
			}
			direct, guest, query, flags, other := set{}, set{}, set{}, set{}, set{}
			note := func(t ast.Expr) {
				key := ident(t)
				op := strings.TrimPrefix(key, "ir.")
				if ops[op] && (key != op || f.Name.Name == "ir") {
					direct[op] = true
				}
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.KeyValueExpr:
					if name == "Options.optimizationSwitches" {
						if key, ok := x.Key.(*ast.BasicLit); ok {
							flags[strings.Trim(key.Value, "\"")] = true
						}
					}
				case *ast.CaseClause:
					if name == "ParseSemanticOptions" {
						for _, item := range x.List {
							if key, ok := item.(*ast.BasicLit); ok {
								flags[strings.Trim(key.Value, "\"")] = true
							}
						}
					}
				case *ast.TypeSwitchStmt:
					for _, c := range x.Body.List {
						for _, t := range c.(*ast.CaseClause).List {
							note(t)
						}
					}
				case *ast.TypeAssertExpr:
					note(x.Type)
				case *ast.SelectorExpr:
					switch x.Sel.Name {
					case "Opcode", "Mnemonic", "Mode", "Operand":
						guest[x.Sel.Name] = true
					case "TakeIf", "Omit", "SiteParameter", "StateBarrier", "Opaque", "Boundary", "AddressParameter", "PDepth", "Guard", "StackDepth":
						other[x.Sel.Name] = true
					}
					if v := ident(x.X); strings.HasSuffix(v, ".Semantic") || v == "semantic" {
						if key := bindings[x.Sel.Name]; key != "" {
							flags[key] = true
						}
					}
				case *ast.IndexExpr:
					if k, ok := x.Index.(*ast.BasicLit); ok && strings.HasSuffix(ident(x.X), ".Enabled") {
						flags[strings.Trim(k.Value, "\"")] = true
					}
					// A generic helper such as single[ir.Return] asserts
					// its type argument on behalf of the caller.
					if !core {
						note(x.Index)
					}
				case *ast.IndexListExpr:
					if !core {
						for _, t := range x.Indices {
							note(t)
						}
					}
				case *ast.CallExpr:
					target := strings.Replace(ident(x.Fun), "pricing.", "cost.", 1)
					if strings.HasPrefix(target, "ir.") {
						target = strings.TrimPrefix(target, "ir.")
					} else if f.Name.Name != "ir" && !strings.HasPrefix(target, "value.") && !strings.HasPrefix(target, "cost.") {
						return true
					}
					if strings.HasPrefix(target, "value.") || strings.HasPrefix(target, "cost.") || queries[target] {
						query[target] = true
					}
				}
				return true
			})
			for key := range flags {
				if refs[key] == nil {
					refs[key] = set{}
				}
				refs[key][path+"#"+name] = true
			}
			if !passes && len(direct)+len(guest)+len(query)+len(flags)+len(other) > 0 {
				audit.Write([]string{path, name, strconv.Itoa(files.Position(fn.Pos()).Line), direct.names(), guest.names(), query.names(), flags.names(), other.names()})
			}
		}
	}
	if passes {
		if err := catalog(audit, refs); err != nil {
			return err
		}
	}
	audit.Flush()
	if err := audit.Error(); err != nil {
		return fmt.Errorf("inventory: %w", err)
	}
	return nil
}

// Recover the field names from the option decoder rather than guessing
// whether an acronym or a shortened flag matches a struct field.
func options(f *ast.File) map[string]string {
	out := map[string]string{}
	if f == nil {
		return out
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "ParseSemanticOptions" {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			c, ok := n.(*ast.CaseClause)
			if !ok || len(c.List) != 1 {
				return true
			}
			key, ok := c.List[0].(*ast.BasicLit)
			if !ok {
				return true
			}
			for _, stmt := range c.Body {
				a, ok := stmt.(*ast.AssignStmt)
				if !ok {
					continue
				}
				for _, lhs := range a.Lhs {
					if v, ok := lhs.(*ast.SelectorExpr); ok && ident(v.X) == "o" {
						out[v.Sel.Name] = strings.Trim(key.Value, "\"")
					}
				}
			}
			return false
		})
	}
	return out
}

func catalog(w *csv.Writer, refs map[string]set) error {
	target := optimization.Target{Compact: true, Shipping: true}
	profiles := map[string][]string{}
	for _, level := range []string{"O0", "O1", "O2", "O3", "Os", "Oz"} {
		plan, err := optimization.Resolve(optimization.Request{Level: level}, target)
		if err != nil {
			return err
		}
		for name, enabled := range plan.Enabled {
			if enabled {
				profiles[name] = append(profiles[name], level)
			}
		}
	}
	// Resolve the complete set together so conditional prerequisites
	// (in particular packed flow for chains) are visible.
	all, err := optimization.Resolve(optimization.Request{Overrides: optimization.PassNames()}, target)
	if err != nil {
		return err
	}
	w.Write([]string{"pass", "requires_with_all_enabled", "compact_shipping_levels", "direct_option_references"})
	for _, row := range all.Passes {
		w.Write([]string{row.Name, strings.Join(row.Requires, " "), strings.Join(profiles[row.Name], " "), refs[row.Name].names()})
	}
	return nil
}
