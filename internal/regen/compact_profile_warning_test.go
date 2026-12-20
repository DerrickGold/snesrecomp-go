package regen

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

func TestPackedRunsWarnWithoutHotBlocks(t *testing.T) {
	for _, tc := range []struct {
		level         string
		override      string
		profile, warn bool
	}{
		{"O1", "packed-runs", false, true},
		{"Oz", "", false, true},
		{"O1", "packed-runs", true, false},
		{"Oz", "no-packed-runs", false, false},
		{"O1", "", false, false},
	} {
		opts := promotedOptions(t, map[uint32][]byte{0x8000: {0xa9, 0x05, 0x85, 0x21, 0x60}}, "func Entry 8000 entry_mx:1,1\n")
		opts.PromotedReport = ""
		opts.CompactCode = true
		opts.Optimization = optimization.Request{Level: tc.level, Profile: "shipping"}
		if tc.override != "" {
			opts.Optimization.Overrides = []string{tc.override}
		}
		if tc.profile {
			if err := os.WriteFile(filepath.Join(opts.ConfigDir, "compact-hot-pcs.txt"), []byte("008000\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		var log strings.Builder
		opts.Progress = func(format string, args ...any) { fmt.Fprintf(&log, format+"\n", args...) }
		if _, err := Run(opts); err != nil {
			t.Fatalf("%+v: %v", tc, err)
		}
		count := strings.Count(log.String(), "warning: packed-runs without compact-hot-pcs.txt")
		if (tc.warn && count != 1) || (!tc.warn && count != 0) {
			t.Fatalf("%+v: unexpected warning count %d\n%s", tc, count, log.String())
		}
	}
}
