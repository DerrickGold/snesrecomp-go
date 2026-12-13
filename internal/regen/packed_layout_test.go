package regen

import (
	"strings"
	"testing"
)

func TestExperimentalPackedLayoutOptions(t *testing.T) {
	for _, mode := range []string{"handlers", "records", "both"} {
		if _, err := Run(Options{ExperimentalPackedLayout: mode}); err == nil || !strings.Contains(err.Error(), "requires --compact-code") {
			t.Fatalf("%s: %v", mode, err)
		}
	}
	if _, err := Run(Options{CompactCode: true, ExperimentalPackedLayout: "invalid"}); err == nil || !strings.Contains(err.Error(), "handlers, records or both") {
		t.Fatalf("invalid: %v", err)
	}
}

func TestPackedFastCountOptions(t *testing.T) {
	if _, err := Run(Options{CompactCode: true, ExperimentalPackedFastCount: 2, ExperimentalSecondarySplit: 2}); err == nil || !strings.Contains(err.Error(), "requires --experimental-packed-secondary-calls") {
		t.Fatalf("split without calls: %v", err)
	}
	for _, count := range []int{-1, 65535} {
		if _, err := Run(Options{CompactCode: true, ExperimentalPackedFastCount: 1, ExperimentalSecondaryCalls: true, ExperimentalSecondarySplit: count}); err == nil || !strings.Contains(err.Error(), "between 1 and 65534") {
			t.Fatalf("split=%d: %v", count, err)
		}
	}
	if _, err := Run(Options{CompactCode: true, ExperimentalSecondaryCalls: true}); err == nil || !strings.Contains(err.Error(), "requires --experimental-packed-fast-count") {
		t.Fatalf("secondary calls without split: %v", err)
	}
	if _, err := Run(Options{ExperimentalPackedFastCount: 1}); err == nil || !strings.Contains(err.Error(), "requires --compact-code") {
		t.Fatalf("standalone: %v", err)
	}
	for _, count := range []int{-1, 254, 256} {
		if _, err := Run(Options{CompactCode: true, ExperimentalPackedFastCount: count}); err == nil || !strings.Contains(err.Error(), "between 1 and 253") {
			t.Fatalf("count=%d: %v", count, err)
		}
	}
}
