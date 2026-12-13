package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDSP1CommandHLERejectsInvalidRequests(t *testing.T) {
	dir := t.TempDir()
	input, output := filepath.Join(dir, "unknown.bin"), filepath.Join(dir, "program.c")
	if err := os.WriteFile(input, make([]byte, 8192), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--experimental-dsp1-hle", "--layout", "little", "--firmware", input, "--out", output}
	if err := translateDsp1(args); err == nil || !strings.Contains(err.Error(), "--native-commands") {
		t.Fatalf("expected native command guard, got %v", err)
	}
	if err := translateDsp1(append(args, "--native-commands")); err == nil || !strings.Contains(err.Error(), "verified") {
		t.Fatalf("expected firmware guard, got %v", err)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatal("rejected HLE request wrote an output")
	}
}
