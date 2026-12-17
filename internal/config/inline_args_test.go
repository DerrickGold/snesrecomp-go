package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInlineArgsDeclarations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bank01.cfg")
	load := func(directive string) (*Config, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte("bank = 01\n"+directive+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return Load(path)
	}
	cfg, err := load("inline_args 8120 12")
	if err != nil || cfg.InlineArgs[0x8120] != 12 {
		t.Fatalf("cfg=%+v err=%v", cfg, err)
	}
	for _, decl := range []string{
		"inline_args", "inline_args 8120", "inline_args 8120 0", "inline_args 8120 -2",
		"inline_args 10000 3", "inline_args oops 1", "inline_args 8120 0x0a",
		"inline_args fffc 1", "inline_args 8120 1 3", "inline_args 8120 2\ninline_args 8120 3",
	} {
		if _, err := load(decl); err == nil {
			t.Errorf("accepted %q", decl)
		}
	}
}
