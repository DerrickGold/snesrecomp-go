package snesrecomp_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestGameAgnosticBoundary makes the module's ownership rule executable. The
// toolchain must build without a game checkout or any game-owned packages.
func TestGameAgnosticBoundary(t *testing.T) {
	for _, relative := range []string{
		"packaging",
		"internal/buildgui",
		"internal/localizationkit",
		"internal/languagecli",
		"internal/fontprobe",
		"internal/uicatalog",
		"internal/workshopart",
		"internal/spcaudio",
	} {
		if _, err := os.Stat(relative); !os.IsNotExist(err) {
			t.Errorf("game-owned path remains in generic module: %s", relative)
		}
	}

	forbiddenText := []string{
		"localizationkit",
		"buildgui",
		"${SNESRECOMP_RUNTIME_ROOT}/../../",
	}
	productionExtensions := map[string]bool{
		".go": true, ".c": true, ".cpp": true, ".inc": true, ".h": true, ".json": true, ".ini": true,
		".js": true, ".mjs": true, ".html": true, ".css": true,
	}
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			// A linked checkout has its own boundary test and module root.
			if path != "." {
				if fi, err := os.Stat(filepath.Join(path, ".git")); err == nil && fi.Mode().IsRegular() {
					return filepath.SkipDir
				}
			}
			if path == ".git" || path == "build" || path == filepath.Join("runtime", "build") || path == filepath.Join("runtime", "development") {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) == ".go" {
			parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, spec := range parsed.Imports {
				importPath, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return err
				}
				// The standalone toolchain uses only its own packages and the
				// standard library. No parent directory or game module is needed.
				domain, _, _ := strings.Cut(importPath, "/")
				const module = "github.com/DerrickGold/snesrecomp-go"
				external := strings.Contains(domain, ".") && importPath != module && !strings.HasPrefix(importPath, module+"/")
				if external || strings.Contains(importPath, "/installer") {
					t.Errorf("%s imports a package outside the toolchain: %s", path, importPath)
				}
			}
		}
		if path == "boundary_test.go" || !productionExtensions[filepath.Ext(path)] {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, forbidden := range forbiddenText {
			if strings.Contains(string(content), forbidden) {
				t.Errorf("%s contains game-owned token %q", path, forbidden)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
