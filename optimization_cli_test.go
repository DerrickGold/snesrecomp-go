package snesrecomp_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

func TestPresetDriverParity(t *testing.T) {
	bin := t.TempDir()
	if out, err := exec.Command("go", "build", "-o", bin, "./cmd/v2regen", "./cmd/snesbuild").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "recomp"), 0755); err != nil {
		t.Fatal(err)
	}
	rom := make([]byte, 32768)
	copy(rom, []byte{0xa9, 3, 0xa9, 7, 0xa2, 2, 0xca, 0xd0, 0xfd, 0x60})
	for path, data := range map[string][]byte{
		"game.sfc": rom, "recomp/bank00.cfg": []byte("bank = 00\nfunc Start 8000 entry_mx:1,1\n"),
	} {
		if err := os.WriteFile(filepath.Join(root, path), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, test := range [][]string{
		{"-O0"}, {"-O1"}, {"-O2"}, {"-O2", "--compact-code", "--profile=shipping"},
		{"-O3", "--compact-code", "--profile=shipping", "-fno-algorithm-fill"},
		{"-Os"}, {"-Oz", "--profile=shipping"},
		{"-O2", "-fno-promote-state"},
		{"-O2", "-fdrop-unreached", "--host-source", "recomp", "--program-report", "reports/program.json", "--promoted-report", "reports/blocks.json", "--promote-budget", "10"},
	} {
		var previous, previousProgram, previousBlocks []byte
		for _, tool := range []string{"snesbuild", "v2regen"} {
			folder := tool + test[0]
			args := append([]string{"regen", "--out-dir", folder, "--optimization-manifest", folder + "/resolved.json"}, test...)
			cmd := exec.Command(filepath.Join(bin, tool), args...)
			cmd.Dir = root
			if tool == "snesbuild" {
				cmd.Dir = bin // driver paths must be relative to the project, not cwd
				cmd.Args = append(cmd.Args, "--root", root)
			}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v %s", cmd.Args, err, out)
			}
			data, err := os.ReadFile(filepath.Join(root, folder, "resolved.json"))
			if err != nil {
				t.Fatal(err)
			}
			var m optimization.Manifest
			if err := json.Unmarshal(data, &m); err != nil || m.Level != test[0][1:] || len(m.Generated) != 64 {
				t.Fatalf("%v: malformed manifest %s", err, data)
			}
			// Only an explicit request from a port may enable clock optimizations.
			for name := range m.Settings {
				if strings.HasPrefix(name, "clock-") {
					t.Errorf("%s %v enabled %s without an explicit clock flag", tool, test, name)
				}
			}
			if previous != nil && !bytes.Equal(data, previous) {
				t.Fatalf("drivers resolved %v differently:\n%s\n%s", test, previous, data)
			}
			previous = data
			if len(test) > 1 && test[1] == "-fdrop-unreached" {
				for name, last := range map[string]*[]byte{"program.json": &previousProgram, "blocks.json": &previousBlocks} {
					path := filepath.Join(root, "reports", name)
					got, err := os.ReadFile(path)
					if err != nil || !json.Valid(got) || (*last != nil && !bytes.Equal(got, *last)) {
						t.Fatalf("%s %s: missing, invalid or different report: %v", tool, name, err)
					}
					*last = got
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}

	// Compare the emitted units, not the manifest provenance. Compatibility
	// flags record a different origin than explicit pass overrides.
	generate := func(folder string, switches ...string) optimization.Manifest {
		t.Helper()
		args := []string{"regen", "--compact-code", "--profile=shipping", "--out-dir", folder, "--optimization-manifest", folder + "/plan.json"}
		cmd := exec.Command(filepath.Join(bin, "v2regen"), append(args, switches...)...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v %s", cmd.Args, err, out)
		}
		data, err := os.ReadFile(filepath.Join(root, folder, "plan.json"))
		if err != nil {
			t.Fatal(err)
		}
		var m optimization.Manifest
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	// Each refinement can be selected without enabling the others.
	refinements := []string{"clock-guards", "clock-shared", "clock-wide", "clock-counters"}
	for _, selected := range refinements {
		args := []string{"-O2", "--clock-header", selected + "/clocks.h", "--clock-hints"}
		if selected == "clock-counters" {
			args = append(args, "-floops", "-fno-entries")
		} else {
			args = append(args, "--clock-coarse")
		}
		m := generate(selected, append(args, "--"+selected)...)
		for _, name := range refinements {
			if (m.Settings[name] == true) != (name == selected) {
				t.Errorf("--%s resolved %s to %v", selected, name, m.Settings[name])
			}
		}
	}

	for _, backend := range []string{"native", "packed"} {
		old := []string{"--prefix", "unused", "--experimental-direct-routes", "--experimental-composed-ir", "--experimental-semantic-ir=calls,graph-state,region-memory"}
		current := []string{"-fdirect-routes", "-fcomposed-ir", "-fcalls", "-fgraph-state", "-fregion-memory"}
		if backend == "packed" {
			old = append(old, "-fpacked-runs", "--experimental-packed-flow", "--experimental-packed-narrow", "--experimental-packed-families", "--experimental-packed-literals")
			current = append(current, "-fpacked-runs", "-fpacked-flow", "-fpacked-narrow", "-fpacked-families", "-fpacked-literals")
		}
		before := generate(backend+"-legacy", old...)
		after := generate(backend+"-current", current...)
		if len(before.Generated) != 64 || before.Generated != after.Generated || before.Source != after.Source {
			t.Errorf("%s compatibility migration changed emitted units: %s vs %s", backend, before.Generated, after.Generated)
		}
	}
}
