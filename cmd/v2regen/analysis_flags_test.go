package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/artifact"
	"github.com/DerrickGold/snesrecomp-go/internal/tooling"
)

func TestAnalysisFlagsDoNotImplicitlySelectCallWidths(t *testing.T) {
	root := t.TempDir()
	romPath, cfg := filepath.Join(root, "game.sfc"), filepath.Join(root, "recomp")
	image := make([]byte, 0x8000)
	copy(image, []byte{0x20, 0, 0x81, 0x60})
	image[0x100] = 0x60
	if err := os.WriteFile(romPath, image, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cfg, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "bank00.cfg"), []byte("bank = 00\nfunc Root 8000 entry_mx:1,1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	shadow, err := tooling.AnalyzeAuthoredShadow(tooling.ShadowAnalysisOptions{ROMPath: romPath, CFGDir: cfg, Jobs: 1})
	if err != nil {
		t.Fatal(err)
	}
	db, err := tooling.BuildStaticAnalysisDatabase(shadow)
	if err != nil {
		t.Fatal(err)
	}
	if len(db.DispatchFacts) != 0 || len(db.EntryFacts) != 0 {
		t.Fatal("fixture is not a zero-fact database")
	}
	dbPath := filepath.Join(root, "facts.json")
	if err := tooling.WriteStaticAnalysisDatabaseFile(dbPath, db); err != nil {
		t.Fatal(err)
	}
	var control artifact.Manifest
	for i, flags := range [][]string{nil, {"--analysis-db", dbPath}, {"--experimental-proven-analysis"}, {"--analysis-db", dbPath, "--experimental-exact-direct-call-mx"}} {
		out := filepath.Join(root, []string{"normal", "database", "automatic", "explicit"}[i])
		args := append([]string{"--rom", romPath, "--cfg-dir", cfg, "--out-dir", out, "--jobs", "1", "--allow-stubs"}, flags...)
		if err := regenerate(args); err != nil {
			t.Fatal(err)
		}
		files, err := artifact.FromDir(out)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			control = files
			continue
		}
		if reflect.DeepEqual(control, files) != (i != 3) {
			t.Fatalf("mode %d did not retain its explicit width policy", i)
		}
	}
}

func TestHiROMAnalysisDBPreservesGeneratedCode(t *testing.T) {
	root := t.TempDir()
	romPath, cfg := filepath.Join(root, "game.sfc"), filepath.Join(root, "recomp")
	image := make([]byte, 0x10000)
	copy(image[0x100:], []byte{0xa5, 0x20, 0x18, 0x69, 1, 0x85, 0x20, 0x60})
	copy(image[0xffc0:], "SYNTHETIC HIROM TEST ")
	image[0xffd5], image[0xffd7] = 0x21, 6
	image[0xffdc], image[0xffdd], image[0xfffd] = 0xff, 0xff, 0x80
	if err := os.WriteFile(romPath, image, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg, "bankc0.cfg"), []byte("bank = C0\nfunc Root 0100 entry_mx:1,1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(root, "facts.json")
	args := []string{"--rom", romPath, "--cfg-dir", cfg, "--jobs", "1"}
	if err := analyze(append(args, "--out-analysis", db)); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"standard", "compact"} {
		t.Run(mode, func(t *testing.T) {
			generate := func(flags ...string) artifact.Manifest {
				t.Helper()
				out := filepath.Join(t.TempDir(), "gen")
				options := append(args, "--out-dir", out)
				if mode == "compact" {
					options = append(options, "--compact-code")
				}
				if err := regenerate(append(options, flags...)); err != nil {
					t.Fatal(err)
				}
				manifest, err := artifact.FromDir(out)
				if err != nil {
					t.Fatal(err)
				}
				return manifest
			}
			if !reflect.DeepEqual(generate(), generate("--analysis-db", db)) {
				t.Fatal("HiROM regeneration changed when loading the saved analysis")
			}
		})
	}
}

func TestExactCallWidthsRefuseDefaultOutput(t *testing.T) {
	err := regenerate([]string{"--experimental-exact-direct-call-mx"})
	if err == nil || !strings.Contains(err.Error(), "refusing to replace src/gen") {
		t.Fatalf("got %v", err)
	}
}
