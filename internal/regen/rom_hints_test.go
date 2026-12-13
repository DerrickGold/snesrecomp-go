package regen

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestROMHintsAreOptionalAndPreserveEmission(t *testing.T) {
	root := t.TempDir()
	options := Options{
		ROMPath: filepath.Join(root, "image.sfc"), ConfigDir: root,
		OutputDir: filepath.Join(root, "gen"), Jobs: 2, CompactCode: true,
		ROMReadHintsOnly: true,
	}
	if _, err := Run(options); err == nil {
		t.Fatal("missing report path accepted")
	}
	image := make([]byte, 0x8000)
	copy(image, []byte{
		0xbf, 0x00, 0x90, 0x00, // LDA $009000,X
		0xbf, 0x00, 0x90, 0x80, // LoROM mirror
		0xbf, 0x00, 0x90, 0x7e, // WRAM
		0xbf, 0x00, 0x90, 0x7f, // WRAM
		0xbf, 0x00, 0x21, 0x00, // device
		0x9f, 0x00, 0x91, 0x00, // store
		0xaf, 0x00, 0x92, 0x00, // unindexed
		0xbd, 0x00, 0x93, // depends on DB
		0xb9, 0x00, 0x94, // depends on DB
		0x1e, 0x00, 0x95, // read-modify-write
		0x60,
	})
	for path, data := range map[string][]byte{
		options.ROMPath:                   image,
		filepath.Join(root, "bank00.cfg"): []byte("bank = 00\nfunc Root 8000 entry_mx:1,1\n"),
	} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(root, "hints.json")
	options.ROMReadHints = path
	if _, err := Run(options); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(options.OutputDir); !os.IsNotExist(err) {
		t.Fatal("report-only mode generated code")
	}
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	first := read(path)
	var report ROMReadHints
	if err := json.Unmarshal(first, &report); err != nil {
		t.Fatal(err)
	}
	if report.FixedROMSites != 2 || report.DynamicBankSites != 2 || report.DecodeIssues != 0 || len(report.Bases) != 1 || report.Bases[0].Offset != 0x1000 || len(report.Bases[0].Sites) != 2 {
		t.Fatalf("incorrect ROM inventory: %+v", report)
	}
	options.ROMReadHintsOnly = false
	options.Jobs = 1
	if _, err := Run(options); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, read(path)) {
		t.Fatal("non-deterministic report")
	}
	plain := options
	plain.ROMReadHints = ""
	plain.OutputDir = filepath.Join(root, "plain")
	if _, err := Run(plain); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bank00_v2.c", "compact_v2.c", "dispatch_v2.c"} {
		if !bytes.Equal(read(filepath.Join(options.OutputDir, name)), read(filepath.Join(plain.OutputDir, name))) {
			t.Errorf("report changed %s", name)
		}
	}
}

func TestROMHintsDeduplicateVariantsAndExcludeHiROMDevices(t *testing.T) {
	image := make(rom.Image, 0x10000)
	image[0xffd5] = 0x21
	image[0xfffd] = 0x80
	graph := &decoder.Graph{Instructions: map[decoder.DecodeKey]*decoder.DecodedInstruction{}}
	for i, base := range []uint32{0xc01100, 0x006000, 0x7e8000, 0x7f8000, 0x806fff, 0x408000, 0xff8000} {
		for mode := uint8(0); mode < 2; mode++ {
			k := decoder.DecodeKey{PC: 0x8000 + uint32(i*4), M: mode, X: mode}
			graph.Instructions[k] = &decoder.DecodedInstruction{Key: k, Instruction: &cpu65816.Instruction{
				Address: k.PC, Opcode: 0xbf, Operand: base, Mnemonic: "LDA", Mode: cpu65816.LONGX, M: mode, X: mode,
			}}
		}
	}
	h := collectROMReadHints(image, []*decoder.Graph{graph, graph}, 1)
	if h.Mapper != "hirom" || h.FixedROMSites != 3 || len(h.Bases) != 2 || h.DecodeIssues != 1 || h.Variants != 3 {
		t.Fatalf("unexpected hints: %+v", h)
	}
	want := ROMReadBase{Offset: 0x1100, Sites: []ROMReadSite{{PC: 0x8000, Base: 0xc01100, Index: ir.X, MaxDecodedReadBytes: 2, MaxDecodedIndexBytes: 2}}}
	if !reflect.DeepEqual(h.Bases[0], want) || h.Bases[1].Offset != 0x8000 || len(h.Bases[1].Sites) != 2 {
		t.Fatalf("incorrectly grouped mirrors or widths: %+v", h.Bases)
	}
}
