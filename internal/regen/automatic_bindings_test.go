package regen

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
)

// Only the ordinary bank config names the public hook. Each LDX supplies
// an immutable cursor to JSR (0,X). The other twelve destinations make a
// sparse selector, and the narrow-only row tests final registry indexing.
func TestAutomaticScriptHookBinding(t *testing.T) {
	var cfg strings.Builder
	cfg.WriteString("bank = 00\nfunc Caller 8000 entry_mx:0,0\nfunc Narrow 8100 entry_mx:1,1\n")
	cfg.WriteString("func Choose 8300 entry_mx:0,0\nfunc Choose 8300 entry_mx:1,0\nhle_func_if 8300 Override Ready source\n")
	image := make([]byte, 0x8000)
	image[0x100] = 0x60
	for j := 0; j <= 12; j++ {
		dest := 0x8300 + j*16
		if j > 0 {
			fmt.Fprintf(&cfg, "func Handler%d %04X entry_mx:0,0\n", j, dest)
		}
		copy(image[6*j:], []byte{0xa2, byte(2 * j), 0x90, 0xfc, 0, 0})
		binary.LittleEndian.PutUint16(image[0x1000+2*j:], uint16(dest))
		copy(image[dest-0x8000:], []byte{0xe6, byte(0x31 + j), 0x60})
	}
	image[6*13] = 0x60
	for _, packed := range []bool{false, true} {
		t.Run(fmt.Sprintf("packed=%t", packed), func(t *testing.T) {
			dir := t.TempDir()
			o := Options{ConfigDir: dir, OutputDir: filepath.Join(dir, "out"), ROMPath: filepath.Join(dir, "test.sfc"),
				CompactCode: true, AllowStubs: true, ExperimentalPackedFlow: packed}
			put := func(name string, data []byte) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			read := func(name string) string {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(o.OutputDir, name))
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			put("test.sfc", image)
			put("compact-code.json", []byte(`"shipping"`))
			put("bank00.cfg", []byte(cfg.String()))
			if packed {
				put("compact-hot-pcs.txt", []byte("008300\n"))
			}
			if _, err := Run(o); err != nil {
				t.Fatal(err)
			}
			registry, original := read("dispatch_v2.c"), read("bank00_v2.c")
			o.ExperimentalScriptCalls = "auto"
			o.Optimization.Manifest = filepath.Join(dir, "passes.json")
			plain, err := Run(o)
			if err != nil {
				t.Fatal(err)
			}
			o.OptimizationReport = filepath.Join(dir, "sites.json")
			reported, err := Run(o)
			if err != nil {
				t.Fatal(err)
			}
			if plain.GeneratedSHA256 == "" || plain.GeneratedSHA256 != reported.GeneratedSHA256 || plain.SemanticSourceSHA256 != reported.SemanticSourceSHA256 {
				t.Fatal("routing report changed the generated program")
			}
			var evidence regenerationCoverage
			data, err := os.ReadFile(o.OptimizationReport)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &evidence); err != nil {
				t.Fatal(err)
			}
			hints := evidence.ScriptRoutes
			if hints == nil || !slices.Equal(hints.Public, []uint32{0x008300}) || len(hints.Continuations) != 12 || len(hints.Destinations) != 13 || !slices.Contains(hints.Readers, "sr_script_resume_routed") {
				t.Fatalf("unexpected final locality hints %+v", hints)
			}
			bank, header, compact := read("bank00_v2.c"), read(scriptCallsHeader), read(codegen.CompactSource)
			if strings.Contains(bank, "sr_compact_run_block") != packed || registry != read("dispatch_v2.c") {
				t.Fatal("unexpected packing or altered public registry")
			}
			if !strings.Contains(registry, "{ 0x008300u, { Choose_M0X0, NULL, Choose_M1X0, NULL }") ||
				!strings.Contains(header, fmt.Sprintf("{0x00008300u,%du}", 1<<24|2)) ||
				!strings.Contains(header, "sr_script_bindings,1u,true}") ||
				strings.Count(header, "{Choose_M0X0, Ready, Override, sr_script_guest_008300, sr_sc_invoke_008300}") != 1 ||
				strings.Contains(compact, "sr_script_bindings") {
				t.Fatalf("missing exact wide hook at dispatch row 2: %s", read(scriptCallsReport))
			}
			// Compare the original wide fallback after the predicate to the
			// entered body. Preserve the entire ordinary narrow wrapper.
			body := func(src, entry string) string {
				t.Helper()
				_, rest, found := strings.Cut(src, "RecompReturn "+entry+" {")
				code, _, end := strings.Cut(rest, "\n}")
				if !found || !end {
					t.Fatalf("missing definition %s", entry)
				}
				return code
			}
			narrow := "Choose_M1X0(CpuState *cpu)"
			_, fallback, ok := strings.Cut(body(original, "Choose_M0X0(CpuState *cpu)"), "\n  }\n")
			guest := body(bank, "sr_script_guest_008300(CpuState *cpu, uint32 _entry_context)")
			if !ok || fallback == "" || !strings.HasSuffix(guest, fallback) || body(original, narrow) != body(bank, narrow) {
				t.Fatalf("changed the decoded fallback or narrow wrapper\nwant suffix %s\ngot %s", fallback, guest)
			}
			if strings.Count(bank, "RecompReturn sr_script_guest_008300(CpuState *cpu, uint32 _entry_context) {") != 1 ||
				strings.Count(bank, "return sr_script_guest_008300(cpu, _entry_context);") != 1 ||
				strings.Count(bank, "if (Ready(cpu, _compiled_entry))") != 2 ||
				strings.Count(bank, "Override(cpu, _compiled_entry);") != 2 ||
				strings.Count(header, "if (!Ready(cpu, entry)) return false;") != 1 ||
				strings.Count(header, "*result = Override(cpu, entry);") != 1 || strings.Contains(header, "h8300_8300:") {
				t.Fatal("public predicates and their one-shot fallback must be preserved")
			}
		})
	}
}
