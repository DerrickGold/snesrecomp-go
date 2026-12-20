package snesrecomp_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

// TestBuildFlagReference checks the published commands, including flags
// registered through shared option structs. Both drivers also support version queries.
func TestBuildFlagReference(t *testing.T) {
	read := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	docs := read("README.md") + "\n" + read("docs/BUILD_FLAGS.md")
	documented := make(map[string]bool)
	for _, token := range regexp.MustCompile(`--[a-z][-a-z0-9]*|\bSNESRECOMP_[A-Z0-9_]+\b`).FindAllString(docs, -1) {
		documented[token] = true
	}
	check := func(source, content, pattern, prefix string) {
		t.Helper()
		matches := regexp.MustCompile(pattern).FindAllStringSubmatch(content, -1)
		if len(matches) == 0 {
			t.Fatalf("no options found in %s", source)
		}
		for _, match := range matches {
			name := prefix + match[1]
			if !documented[name] {
				t.Errorf("%s: document %s in README.md or docs/BUILD_FLAGS.md", source, name)
			}
		}
	}

	for _, path := range []string{"runtime/runner.cmake", "runtime/CMakeLists.txt"} {
		check(path, read(path), `(?m)^(?:option\(|set\()(SNESRECOMP_[A-Z0-9_]+)(?:\s+"[^"]*" CACHE|\s+"[^"]*" (?:ON|OFF)\))`, "")
	}
	const config = "runtime/include/snesrecomp/runtime_config.h"
	check(config, strings.TrimPrefix(read(config), "#ifndef SNESRECOMP_RUNTIME_CONFIG_H"), `(?m)^#ifndef (SNESRECOMP_[A-Z0-9_]+)\b`, "")

	dir := t.TempDir()
	build := exec.Command("go", "build", "-o", dir, "./cmd/snesbuild", "./cmd/v2regen")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build CLI help: %v\n%s", err, output)
	}
	for tool, commands := range map[string][]string{
		"v2regen":   {"regen", "analyze", "materialize", "cache-plan", "dsp1", "gsu", "hot-blocks", "sync-funcs", "metadata", "emit-function"},
		"snesbuild": {"regen", "analyze", "materialize", "configure", "build", "all", "runtime archive", "install", "doctor", "toolchain fetch", "sdl stage", "sdl resolve", "replay-bench"},
	} {
		bin := filepath.Join(dir, tool)
		if runtime.GOOS == "windows" {
			bin += ".exe"
		}
		for _, arg := range []string{"--version", "version"} {
			output, err := exec.Command(bin, arg).CombinedOutput()
			if err != nil || !strings.HasPrefix(string(output), tool+" ") || !strings.Contains(string(output), " (revision ") {
				t.Fatalf("%s %s: %v\n%s", tool, arg, err, output)
			}
		}
		for _, command := range commands {
			args := append(strings.Fields(command), "-h")
			cmd := exec.Command(bin, args...)
			cmd.Dir = dir
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s %s -h: %v\n%s", tool, command, err, output)
			}
			check(tool+" "+command, string(output), `(?m)^  -([a-z][-a-z0-9]*)\b`, "--")
			if command == "regen" || command == "all" {
				current, compatibility, ok := strings.Cut(string(output), "\nCompatibility switches")
				if !ok || !strings.Contains(compatibility, "  -prune-proven-call-mx  use -fprune-proven-call-mx") {
					t.Errorf("%s %s: missing compatibility help", tool, command)
				}
				if tool == "v2regen" && (!strings.Contains(compatibility, "  -experimental-semantic-ir LIST") ||
					strings.Contains(current, "-experimental-semantic-ir")) {
					t.Error("keep the legacy pass list in compatibility help")
				}
				words := " " + strings.Join(strings.Fields(current), " ") + " "
				for _, name := range optimization.PassNames() {
					if !strings.Contains(docs, "`"+name+"`") {
						t.Errorf("document guest pass %q in README.md or docs/BUILD_FLAGS.md", name)
					}
					if !strings.Contains(words, " "+name+" ") {
						t.Errorf("%s %s: missing guest pass %q in help", tool, command, name)
					}
				}
			}
		}
	}
}
