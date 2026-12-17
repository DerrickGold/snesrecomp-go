package script

import (
	"strings"
	"testing"
)

func TestAutomaticPublicHookChain(t *testing.T) {
	f := newDiscoveryFixture(t)
	f.add(0x8100, 0xfc, 0, 0, 0x60)
	// Only the first wrapper is a root. Both are registered source hooks.
	// The guest bodies suggest the next two records, but neither licenses
	// skipping a predicate or reusing any pre-hook register state.
	f.add(0x8200, 0xe8, 0xe8, 0x7c, 0, 0)
	f.add(0x8300, 0xe8, 0xe8, 0x7c, 0, 0)
	f.p.Entries[0x8200] = []string{"hle_func_if:First:FirstReady:source"}
	f.p.Entries[0x8300] = []string{"hle_func_if:Second:SecondReady:source"}
	f.add(0x8400, 0x85, 0x40, 0x86, 0x42, 0x84, 0x44, 0x60) // STA, STX, STY, RTS
	f.put(0x9000, 0x8200, 0x8300, 0x8400)
	h, err := f.p.Generate(f.image, Config{Automatic: true, Sites: []uint16{0x8100}, Heads: []uint16{0x8200}})
	if err != nil || !strings.Contains(h, "h8400_8400:") || strings.Contains(h, "h8200_8200:") ||
		strings.Contains(h, "h8300_8300:") || strings.Contains(h, "FirstReady") || strings.Contains(h, "SecondReady") {
		t.Fatalf("expected two opaque hooks and one compiled continuation: %v", err)
	}
}
