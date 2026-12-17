package regen

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/config"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/emitter"
)

func TestScriptCallsConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "contract")
	read := func(text string) (*scriptCallSpec, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return loadScriptCalls(path)
	}
	const basic = "bank 02\nsites 9120 9132\nheads A540 $a560\n"
	s, err := read("# opt in\n" + basic + "transparent Draw Sync # approved\nleaves Finish\nreturn-leaves Emit\ndsp1\n")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.cfg.ReturnLeaves, []string{"Emit"}) || s.bank != 2 || !s.cfg.DSP1 || !slices.Equal(s.cfg.Sites, []uint16{0x9120, 0x9132}) || !slices.Equal(s.cfg.Heads, []uint16{0xa540, 0xa560}) || !slices.Equal(s.cfg.Transparent, []string{"Draw", "Sync"}) || !slices.Equal(s.cfg.Leaves, []string{"Finish"}) {
		t.Fatalf("bad config %+v", s)
	}
	for _, bad := range []string{"", "bank 03\nheads a000", "bank 03\nsites 8300", "sites 9120\nheads a540", basic + "bank 03", basic + "sites 10000", basic + "sites 9120", basic + "transparent foo-bar", basic + "leaves Draw\ntransparent Draw", basic + "leaves", basic + "dsp1 off", basic + "dsp1\ndsp1", basic + "unsafe", basic + "return-leaves Same\nleaves Same", basic + "return-leaves Same Same", basic + "return-leaves"} {
		if _, err := read(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestScriptCallsPublicGraphAndBarriers(t *testing.T) {
	root := decoder.DecodeKey{PC: 0x008110}
	graph := &decoder.Graph{Entry: root, Instructions: map[decoder.DecodeKey]*decoder.DecodedInstruction{}}
	for pc := root.PC; pc <= 0x8120; pc++ {
		k := decoder.DecodeKey{PC: pc}
		graph.Instructions[k] = &decoder.DecodedInstruction{Key: k, Instruction: &cpu65816.Instruction{Opcode: 0xea, Address: pc, Mnemonic: "NOP", Length: 1}}
	}
	hook := config.HLEFunctionIf{Function: "Approved", Predicate: "Ready", SourceAware: true}
	family := hook
	family.Family = "demo"
	b := &bankState{Config: &config.Config{
		Entries:        []config.Entry{{Start: 0x8110}, {Start: 0x811a, EntryMX: config.MX{M: 1}}, {Start: 0x811b}, {Start: 0x811c}},
		HLEFunctionsIf: map[uint16]config.HLEFunctionIf{0x8110: hook, 0x8111: hook, 0x811b: family},
		HLEFunctions:   map[uint16]string{0x8112: "Opaque"}, HLEDispatch: map[uint16]string{0x8113: "CheckDispatch"},
		HLESPCUpload: []uint16{0x8114}, ExcludeRanges: []config.Range{{Start: 0x8115, End: 0x8117}},
		IndirectDispatch: []config.IndirectDispatch{{SitePC: 0x8117}}, RTSDispatch: []config.RTSDispatch{{SitePC: 0x8118}},
	}}
	other := &bankState{ID: 1, Config: &config.Config{ForceVariantAt: map[uint32]config.MX{0x8119: {M: 1}}}}
	repo := repository{banks: []*bankState{b, other}}
	results := []*emitter.FunctionResult{{Graph: graph}, {Graph: graph}, {Graph: &decoder.Graph{Entry: decoder.DecodeKey{PC: 0x811b}}}, {DecodeBudgetStub: true, Graph: &decoder.Graph{Entry: decoder.DecodeKey{PC: 0x811c}}}}
	prog, err := repo.scriptProgram(b, results)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(prog.Entries[0x8110], []string{"hle_func_if:Approved:Ready:source"}) || prog.Nodes[0x8120] == nil {
		t.Fatal("lost approved entry or plain interior instruction")
	}
	for _, pc := range []uint16{0x8111, 0x8112, 0x8113, 0x8114, 0x8115, 0x8116, 0x8117, 0x8118, 0x8119, 0x811b} {
		if prog.Nodes[pc] != nil || len(prog.Entries[pc]) == 0 {
			t.Fatalf("failed to guard %04X", pc)
		}
	}
	for _, pc := range []uint16{0x811a, 0x811c, 0x8120} {
		if _, found := prog.Entries[pc]; found {
			t.Fatalf("added nonpublic handler %04X", pc)
		}
	}
	if _, err := repo.scriptProgram(b, results[:2]); err == nil {
		t.Fatal("mismatched graph slice accepted")
	}
}

func TestScriptCallsPreserveRdnmiReadSites(t *testing.T) {
	const bank = 2
	// Both handler layers share this graph. The overlapping entry at $8116
	// must not reintroduce a read removed from the enclosing handler.
	body := []byte{
		0xad, 0x10, 0x42, // 8100 LDA $4210
		0xae, 0x0f, 0x42, // 8103 LDX $420F spans RDNMI
		0x8d, 0x10, 0x42, // 8106 STA $4210
		0xad, 0x0e, 0x42, // 8109 LDA $420E
		0xbd, 0x10, 0x42, // 810C LDA $4210,X
		0xa9, 0x10, 0x42, // 810F LDA #$4210
		0xaf, 0x10, 0x42, 0x7e, // 8112 LDA $7E4210
		0xcf, 0x0f, 0x42, 0x80, // 8116 CMP $80420F
		0xaf, 0x10, 0x42, 0x00, // 811A LDA $004210
	}
	b := &bankState{ID: bank, Config: &config.Config{Entries: []config.Entry{{Start: 0x8100}, {Start: 0x8116}}}}
	var results []*emitter.FunctionResult
	for _, e := range b.Config.Entries {
		g := &decoder.Graph{Entry: decoder.DecodeKey{PC: bank<<16 | uint32(e.Start)}, Instructions: map[decoder.DecodeKey]*decoder.DecodedInstruction{}}
		for off := int(e.Start) - 0x8100; off < len(body); {
			i, err := cpu65816.Decode(body, off, uint16(0x8100+off), bank, 0, 0)
			if err != nil {
				t.Fatal(err)
			}
			k := decoder.DecodeKey{PC: i.Address}
			g.Instructions[k] = &decoder.DecodedInstruction{Key: k, Instruction: i}
			off += int(i.Length)
		}
		results = append(results, &emitter.FunctionResult{Graph: g})
	}
	for _, tc := range []struct {
		sites, wram bool
		blocked     []uint16
	}{
		{false, false, nil},
		{true, false, []uint16{0x8100, 0x8103, 0x8112, 0x8116, 0x811a}},
		{true, true, []uint16{0x8100, 0x8103, 0x8116, 0x811a}},
	} {
		repo := repository{banks: []*bankState{b}, rdnmiReadSites: tc.sites, directWRAM: tc.wram}
		prog, err := repo.scriptProgram(b, results)
		if err != nil {
			t.Fatal(err)
		}
		for k := range results[0].Graph.Instructions {
			pc := uint16(k.PC)
			want := slices.Contains(tc.blocked, pc)
			if (prog.Nodes[pc] == nil) != want || (len(prog.Entries[pc]) != 0) != want {
				t.Errorf("sites=%t wram=%t $%04X: node=%v obligations=%v, want blocked=%t", tc.sites, tc.wram, pc, prog.Nodes[pc], prog.Entries[pc], want)
			}
		}
	}
}

func TestScriptCallsRequireFullShipping(t *testing.T) {
	cfg := t.TempDir()
	for _, o := range []Options{{}, {CompactCode: true}, {OnlyBanks: map[byte]struct{}{0: {}}}, {CompactCode: true, ROMReadHints: "hints", ROMReadHintsOnly: true}} {
		o.ConfigDir, o.OutputDir, o.ExperimentalScriptCalls = cfg, t.TempDir(), "missing"
		if _, err := Run(o); err == nil || !strings.Contains(err.Error(), "--experimental-script-calls requires") {
			t.Fatalf("bad profile error: %v", err)
		}
	}
}

func TestAutoScriptReportCollision(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, scriptCallsReport)
	o := Options{OutputDir: dir, ExperimentalScriptCalls: "auto", RegionReport: path}
	if err := o.validateReportPaths(); err == nil {
		t.Fatal("shared automatic and region report")
	}
	o.RegionReport = ""
	if err := os.WriteFile(path, []byte("user file"), 0600); err != nil {
		t.Fatal(err)
	}
	if isGeneratedDiscovery(path) || o.validateReportPaths() == nil {
		t.Fatal("would replace an unrelated report")
	}
	if err := os.WriteFile(path, []byte(`{"mode":"auto","banks":[],"admitted_roots":0}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := o.validateReportPaths(); err != nil {
		t.Fatal(err)
	}
}
