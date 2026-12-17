package regen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/config"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
)

// Exercise the normal shipping path, not a separate decode for the report.
func hookReport(t *testing.T, cfg string, suppress bool) hookInventory {
	t.Helper()
	dir := t.TempDir()
	image := make([]byte, 0x8000)
	copy(image, []byte{0xe6, 0x10, 0x60})
	copy(image[0x100:], []byte{0xe2, 0x30, 0x6c, 0x34, 0x12}) // SEP, JMP ($1234)
	copy(image[0x200:], []byte{0xe2, 0x10, 0x02, 0xaa})       // SEP, COP
	copy(image[0x300:], []byte{0xe2, 0x30, 0x02, 0xbb})       // decoded, replaced by a stub
	for name, body := range map[string][]byte{
		"compact-code.json": []byte(`"shipping"`), "bank00.cfg": []byte("bank = 00\n" + cfg), "rom.sfc": image,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	o := Options{ROMPath: filepath.Join(dir, "rom.sfc"), ConfigDir: dir, OutputDir: filepath.Join(dir, "out"),
		CompactCode: true, NoHLEHooks: suppress, AllowStubs: true, ExperimentalPackedFlow: true, Jobs: 1}
	o.Optimization.Manifest = filepath.Join(dir, "manifest.json")
	before, err := Run(o)
	if err != nil {
		t.Fatal(err)
	}
	o.OptimizationReport = filepath.Join(dir, "report.json")
	after, err := Run(o)
	if err != nil {
		t.Fatal(err)
	}
	if before.GeneratedSHA256 == "" || before.SemanticSourceSHA256 == "" || before.GeneratedSHA256 != after.GeneratedSHA256 || before.SemanticSourceSHA256 != after.SemanticSourceSHA256 {
		t.Fatal("inventory changed emitted or semantic hash")
	}
	data, err := os.ReadFile(o.OptimizationReport)
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Hooks hookInventory `json:"game_hooks"`
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	h := report.Hooks
	if h.Kept == nil || h.Suppressed == nil || h.Authored != len(h.Kept)+len(h.Suppressed) {
		t.Fatalf("missing or inconsistent declarations: %+v", h)
	}
	return h
}

func TestGameHookInventoryFiltering(t *testing.T) {
	const cfg = `func Start 8000 entry_mx:0,0
func Start 8000 entry_mx:1,0
hle_func_if 8000 Fast Ready source family=counter
hle_func_if 8070 Other Check
`
	on, off := hookReport(t, cfg, false), hookReport(t, cfg, true)
	if on.Authored != 2 || len(on.Suppressed) != 0 || len(off.Kept) != 0 || !reflect.DeepEqual(on.Kept, off.Suppressed) {
		t.Fatalf("lost declarations: kept %+v / suppressed %+v", on, off)
	}
	active, unused := on.Kept[0], on.Kept[1]
	if active.Kind != "hle_func_if" || active.Function != "Fast" || active.Predicate != "Ready" || active.Family != "counter" || !active.SourceAware ||
		!reflect.DeepEqual(active.Contexts, []hookContext{{0x8000, 0, 0, "decoded_entry"}, {0x8000, 1, 0, "decoded_entry"}}) ||
		unused.Function != "Other" || unused.Contexts == nil || len(unused.Contexts) != 0 {
		t.Fatalf("wrong identities or widths: %+v", on.Kept)
	}
}

func TestGameHookInventorySitesAndStubs(t *testing.T) {
	h := hookReport(t, `func Jump 8100 entry_mx:0,0
func Jump 8100 entry_mx:1,1
func Trap 8200 entry_mx:0,0
func Native 8300 entry_mx:0,0
func Upload 8400 entry_mx:1,1
hle_dispatch 8102 Dispatch
cop_dispatch Cop
hle_func 8300 NativeBody
hle_spc_upload 8400 long
hle_spc_upload 8400 long
hle_spc_upload 8450
`, false)
	addr := func(pc uint32) *uint32 { return &pc }
	want := []gameHook{
		{Kind: "cop_dispatch", Function: "Cop", Contexts: []hookContext{{0x8202, 0, 1, "decoded_site"}}},
		{Kind: "hle_dispatch", PC: addr(0x8102), Function: "Dispatch", Contexts: []hookContext{{0x8102, 1, 1, "decoded_site"}}},
		{Kind: "hle_func", PC: addr(0x8300), Function: "NativeBody", Contexts: []hookContext{{0x8300, 0, 0, "unconditional_stub"}}},
		{Kind: "hle_spc_upload", PC: addr(0x8400), SPCReturn: "long", Contexts: []hookContext{{0x8400, 1, 1, "spc_upload_stub"}}},
		{Kind: "hle_spc_upload", PC: addr(0x8450), SPCReturn: "legacy", Contexts: []hookContext{}},
	}
	if !reflect.DeepEqual(h.Kept, want) || len(h.Suppressed) != 0 {
		t.Fatalf("unexpected site or stub inventory: %+v", h)
	}
}

func TestGameHookInventoryMissingGraph(t *testing.T) {
	cfg := &config.Config{HLEFunctionsIf: map[uint16]config.HLEFunctionIf{0x9000: {Function: "F", Predicate: "P", SourceAware: true, StandaloneEntry: true}}}
	for _, mx := range []config.MX{{M: 1}, {}, {X: 1}} {
		cfg.Entries = append(cfg.Entries, config.Entry{Start: 0x9000, EntryMX: mx})
	}
	banks := []*bankState{{ID: 5, Config: cfg}}
	h := collectGameHooks(banks, true)
	clear(cfg.HLEFunctionsIf)
	h.addContexts(banks, map[byte][]*emitter.FunctionResult{5: {{DecodeBudgetStub: true}, {}, {GarbageBRK: new(uint16)}}})
	want := []hookContext{{0x59000, 0, 0, "no_graph"}, {0x59000, 0, 1, "garbage_trap"}, {0x59000, 1, 0, "decode_budget_stub"}}
	if len(h.Suppressed) != 1 || !h.Suppressed[0].StandaloneEntry || h.Suppressed[0].Bank != 5 || !reflect.DeepEqual(h.Suppressed[0].Contexts, want) {
		t.Fatalf("invented a decoded fallback: %+v", h)
	}
}
