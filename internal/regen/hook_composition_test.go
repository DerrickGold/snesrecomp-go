package regen

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

// A has private work before B and again on normal return. The final two
// definitions on each side must survive even if B's original body was empty.
// The callback can inspect all incoming fields and change them on return.
func TestGraphStateAroundUserHook(t *testing.T) {
	for _, packed := range []bool{false, true} {
		for _, tc := range []struct {
			name, hook string
			fallback   bool
		}{
			{"decoded", "", true}, {"replacement", "hle_func 8100 HostB", false},
			{"conditional", "hle_func_if 8100 HostB CheckB", true},
			{"guarded caller", "hle_func_if 8000 HostA CheckA", true},
			{"dispatch", "hle_dispatch 810B RouteB", true},
		} {
			t.Run(fmt.Sprintf("%s/packed=%v", tc.name, packed), func(t *testing.T) {
				o := presetFixture(t)
				image := make([]byte, 32768)
				// LDX #1, TXY, TYX, LDX #2, LDY #3. The first three definitions
				// become dead in successive rounds of the same graph.
				chain := []byte{0xa2, 1, 0, 0x9b, 0xbb, 0xa2, 2, 0, 0xa0, 3, 0}
				n := copy(image, chain)
				n += copy(image[n:], []byte{0x20, 0, 0x81})
				n += copy(image[n:], chain)
				image[n] = 0x60
				n = 0x100 + copy(image[0x100:], chain)
				if tc.name == "dispatch" {
					copy(image[n:], []byte{0x6c, 0x34, 0x12})
				} else {
					image[n] = 0x60
				}
				cfg := "bank = 00\nfunc Caller 8000 entry_mx:0,0\nfunc Child 8100 entry_mx:0,0\n" + tc.hook + "\n"
				write := func(f string, b []byte) {
					if err := os.WriteFile(f, b, 0600); err != nil {
						t.Fatal(err)
					}
				}
				write(filepath.Join(o.ConfigDir, "bank00.cfg"), []byte(cfg))
				write(o.ROMPath, image)
				o.CompactCode = true
				names := []string{"graph-state"}
				if packed {
					names = append(names, "packed-runs")
					o.ExperimentalPackedFlow = true
					write(filepath.Join(o.ConfigDir, "compact-hot-pcs.txt"), []byte("009000\n"))
				}
				o.Optimization = optimization.Request{Profile: "shipping", Overrides: names}
				o.OptimizationReport = filepath.Join(o.ConfigDir, "sites.json")
				if _, err := Run(o); err != nil {
					t.Fatal(err)
				}
				var sites struct{ Sites map[string][]uint32 }
				data, err := os.ReadFile(o.OptimizationReport)
				if err != nil || json.Unmarshal(data, &sites) != nil {
					t.Fatal(err)
				}
				got := sites.Sites["STATE_ERASE"]
				want := []uint32{0x8000, 0x8003, 0x8004, 0x800e, 0x8011, 0x8012}
				if tc.fallback {
					want = append(want, 0x8100, 0x8103, 0x8104)
				}
				slices.Sort(got)
				if !slices.Equal(got, want) {
					t.Errorf("erased %x, want %x", got, want)
				}
				files, _ := filepath.Glob(filepath.Join(o.OutputDir, "*.c"))
				var src strings.Builder
				for _, f := range files {
					b, err := os.ReadFile(f)
					if err != nil {
						t.Fatal(err)
					}
					src.Write(b)
				}
				fields := strings.Fields(tc.hook)
				for _, fn := range fields[min(2, len(fields)):] {
					if !strings.Contains(src.String(), fn+"(") {
						t.Errorf("missing callback %s", fn)
					}
				}
			})
		}
	}
}
