package regen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPackedPlacementPolicy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []string{`{}`, `{"native_units":-1}`, `{"handler_swaps":2}`, `{"native_units":1,"preferred_pcs":[16777216]}`, `{"native_units":1,"votes":[]}`, `{"native_units":1} {}`} {
		write(s)
		if _, err := readPlacement(path, 1); err == nil {
			t.Fatal("accepted invalid policy", s)
		}
	}
	write(`{"native_units":10,"handler_swaps":1,"preferred_pcs":[16777215,1,1]}`)
	if _, err := readPlacement(path, 0); err == nil {
		t.Fatal("exchange requires a direct table")
	}
	p, err := readPlacement(path, 1)
	if err != nil || p.NativeUnits != 10 || p.HandlerSwaps != 1 || len(p.Preferred) != 2 || !p.Preferred[0xffffff] || !p.Preferred[1] {
		t.Fatal(p, err)
	}
	if _, err := Run(Options{ExperimentalPackedPlacement: path}); err == nil || !strings.Contains(err.Error(), "--experimental-packed-placement") {
		t.Fatal(err)
	}
}
