package regen

import (
	"path/filepath"
	"testing"
)

// TestPromotedObservers subscribes to one kind of event at a time. Promoted
// code sends none for its blocks, its writes to work RAM and its jumps, so
// either it does not run, or the observer has no interest in any of these.
// The log of both runs has every event and what it says.
func TestPromotedObservers(t *testing.T) {
	for _, trace := range []string{"FULL", "LATEST"} {
		for _, output := range []string{"ordinary", "packed"} {
			t.Run(trace+" "+output, func(t *testing.T) {
				options := promotedOptions(t, promotedProgram, promotedProgramConfig)
				checkedOutput(&options, output)
				promotedRun(t, options)
				build := filepath.Join(t.TempDir(), "build")
				buildPromotedCheck(t, build, options, "-DBLOCK_TRACE="+trace)
				for _, tc := range []struct {
					observer string
					// Whether there is something to see, and then no fast code.
					sees bool
				}{
					{"", false}, {"others", false}, {"writes", true}, {"registers", true}, {"dispatch", true},
					{"blocks", trace == "FULL"}, {"checkpoint", trace == "FULL"},
				} {
					if tc.observer != "" {
						t.Setenv("SR_CHECK_OBSERVE", tc.observer)
					}
					sums, out := runPromotedCheck(t, build, options, 40)
					if sums["failed"] != 0 || sums["equal"] < 1000 {
						t.Errorf("%q: %v\n%s", tc.observer, sums, out)
					}
					if fast := sums["whole"] + sums["handed_back"] + sums["only_below"]; tc.sees && fast != 0 || !tc.sees && sums["whole"] < 100 {
						t.Errorf("%q: %v", tc.observer, sums)
					}
					// Registers have no events here, the harness stands in for them.
					if tc.sees != (sums["observed"] != 0) && tc.observer != "registers" {
						t.Errorf("%q: %d events", tc.observer, sums["observed"])
					}
					t.Logf("%-12q %v", tc.observer, sums)
				}
			})
		}
	}
}
