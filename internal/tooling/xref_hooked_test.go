package tooling

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// xrefRow is the part of a reference the caller-list tests compare.
type xrefRow struct {
	pc, owner uint32
	m, x      uint8
	hooked    bool
}

func xrefRows(report XrefReport) []xrefRow {
	var rows []xrefRow
	for _, reference := range report.References {
		for _, owner := range reference.FunctionEntries {
			rows = append(rows, xrefRow{
				pc: reference.PC, owner: owner, m: reference.LiveMX.M, x: reference.LiveMX.X,
				hooked: reference.InHookedBody,
			})
		}
	}
	return rows
}

// The authored PHA/RTS dispatch at $8005 is the only root for the hooked
// handler at $8200. It calls a second hook at $8300. Both that hook and the
// ordinary routine at $8400 call $9100. The wide routine at $8500 has an
// extra X1 entry from configuration alone, independent of decoded callers.
func xrefHookedFixture(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	image := make([]byte, 0x8000)
	put := func(pc uint16, code ...byte) { copy(image[pc-0x8000:], code) }
	put(0x8000,
		0xC2, 0x30, // REP #$30
		0xAD, 0x00, 0x81, // LDA $8100 (handler-1)
		0x48,       // PHA            <- authored dispatch site
		0xE2, 0x20, // SEP #$20
		0x60, // RTS (enters the handler)
		0x60, // $8009: RTS, the handlers' return continuation
	)
	put(0x8100, 0xFF, 0x81) // handler-1 = $81FF -> handler $8200
	put(0x8200,
		0x22, 0x00, 0x90, 0x00, // JSL $00:9000
		0x22, 0x00, 0x83, 0x00, // JSL $00:8300
		0x60, // RTS
	)
	put(0x8300, 0x20, 0x00, 0x91, 0x6B)       // JSR $9100; RTL
	put(0x8400, 0x20, 0x00, 0x91, 0x60)       // JSR $9100; RTS
	put(0x8500, 0x22, 0x00, 0x92, 0x00, 0x6B) // JSL $00:9200; RTL
	put(0x8600, 0xC2, 0x30, 0x22, 0x00, 0x85, 0x00, 0x6B)
	put(0x9000, 0x6B)
	put(0x9100, 0x60)
	put(0x9200, 0x6B)
	romPath := filepath.Join(root, "fixture.sfc")
	if err := os.WriteFile(romPath, image, 0o644); err != nil {
		t.Fatal(err)
	}
	cfgDir := filepath.Join(root, "recomp")
	writeTestFile(t, filepath.Join(cfgDir, "bank00.cfg"), `bank = 00
func Events 8000 entry_mx:1,1
indirect_dispatch 8005 1 idx:A tables:8100 ret:8009 sep:20
hle_func_if 8200 Hook_Handler Hook_HandlerEntry
hle_func_if 8300 Hook_Leaf Hook_LeafEntry
func Plain 8400 entry_mx:1,1
func Wide 8500 entry_mx:0,0 entry_mx:0,1
func WideCaller 8600 entry_mx:1,1
`)
	return romPath, cfgDir
}

func TestBuildXrefReportsCallSitesInsideHookedBodies(t *testing.T) {
	romPath, cfgDir := xrefHookedFixture(t)
	cases := []struct {
		name   string
		target uint32
		want   []xrefRow
	}{
		{"hooked handler reached only by authored dispatch", 0x009000, []xrefRow{
			{pc: 0x008200, owner: 0x008200, m: 1, x: 0, hooked: true},
		}},
		{"hooked routine called only from a hooked body, plus an ordinary caller", 0x009100, []xrefRow{
			{pc: 0x008300, owner: 0x008300, m: 1, x: 0, hooked: true},
			{pc: 0x008400, owner: 0x008400, m: 1, x: 1, hooked: false},
		}},
		{"hooked entry itself", 0x008300, []xrefRow{
			{pc: 0x008204, owner: 0x008200, m: 1, x: 0, hooked: true},
		}},
		{"authored X1 root without an X1 caller", 0x009200, []xrefRow{
			{pc: 0x008500, owner: 0x008500, m: 0, x: 0},
			{pc: 0x008500, owner: 0x008500, m: 0, x: 1},
		}},
		{"ordinary caller unchanged", 0x008500, []xrefRow{
			{pc: 0x008602, owner: 0x008600, m: 0, x: 0},
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			report, err := BuildXref(XrefOptions{
				ROMPath: romPath, CFGDir: cfgDir, Jobs: 2,
				Query: XrefQuery{Address: test.target, Bits: 24}, AccessFilter: "control",
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := xrefRows(report); !slices.Equal(got, test.want) {
				t.Fatalf("callers of $%06X = %+v, want %+v", test.target, got, test.want)
			}
		})
	}

	report, err := BuildXref(XrefOptions{
		ROMPath: romPath, CFGDir: cfgDir, Jobs: 1,
		Query: XrefQuery{Address: 0x009100, Bits: 24}, AccessFilter: "control",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(report.References[0].HookedOwners, []uint32{0x008300}) || report.References[1].HookedOwners != nil {
		t.Fatalf("hooked owners = %v / %v", report.References[0].HookedOwners, report.References[1].HookedOwners)
	}
	var text bytes.Buffer
	if err := WriteXrefReport(&text, report, "text"); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(text.String()), "\n")
	if len(lines) != 3 || !strings.HasSuffix(lines[1], "in_hooked_body=$00:8300") || strings.Contains(lines[2], "in_hooked_body") {
		t.Fatalf("text report does not mark exactly the hooked row:\n%s", text.String())
	}
	var encoded bytes.Buffer
	if err := WriteXrefReport(&encoded, report, "json"); err != nil {
		t.Fatal(err)
	}
	if strings.Count(encoded.String(), `"in_hooked_body": true`) != 1 || strings.Count(encoded.String(), `"in_hooked_body": false`) != 1 {
		t.Fatalf("json report does not carry in_hooked_body on every row:\n%s", encoded.String())
	}
}

// A 24-bit raw-word query outside bank $00 compared the bare 16-bit word with
// the full address and never matched.
func TestBuildXrefRawWordsMatchTheQueryBank(t *testing.T) {
	root := t.TempDir()
	image := make([]byte, 0x10000)
	image[0x0000] = 0x60                           // $00:8000 RTS
	copy(image[0x8000:], []byte{0x20, 0x34, 0x92}) // $01:8000 JSR $9234
	image[0x8003] = 0x60
	romPath := filepath.Join(root, "fixture.sfc")
	if err := os.WriteFile(romPath, image, 0o644); err != nil {
		t.Fatal(err)
	}
	cfgDir := filepath.Join(root, "recomp")
	writeTestFile(t, filepath.Join(cfgDir, "bank00.cfg"), "bank = 00\nfunc Root 8000 entry_mx:1,1\n")
	writeTestFile(t, filepath.Join(cfgDir, "bank01.cfg"), "bank = 01\nfunc Other 8000 entry_mx:1,1\n")
	report, err := BuildXref(XrefOptions{
		ROMPath: romPath, CFGDir: cfgDir, Jobs: 1,
		Query: XrefQuery{Address: 0x019234, Bits: 24}, IncludeRawWords: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.RawWords) != 1 || report.RawWords[0].PC != 0x018001 || report.RawWords[0].Target != 0x9234 {
		t.Fatalf("raw words = %+v", report.RawWords)
	}
}

// Exercise the range query used by caller inventories, including bank-local
// JSRs, a cross-bank JSL and multiple entry widths. No game checkout is needed.
func TestBuildXrefCensusCallers(t *testing.T) {
	romPath, cfgDir := xrefHookedFixture(t)
	image, err := os.ReadFile(romPath)
	if err != nil {
		t.Fatal(err)
	}
	// Add a second bank which calls $00:9000 and its own $9100.
	image = append(image, make([]byte, 0x8000)...)
	copy(image[0x8000:], []byte{0x22, 0x00, 0x90, 0x00, 0x20, 0x00, 0x91, 0x60})
	image[0x9100] = 0x60
	if err := os.WriteFile(romPath, image, 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(cfgDir, "bank01.cfg"), "bank = 01\nfunc Cross 8000 entry_mx:1,1\n")
	end := XrefQuery{Address: 0x01ffff, Bits: 24}
	report, err := BuildXref(XrefOptions{
		ROMPath: romPath, CFGDir: cfgDir, Jobs: 2,
		Query: XrefQuery{Address: 0x008000, Bits: 24}, QueryEnd: &end, AccessFilter: "control",
	})
	if err != nil {
		t.Fatal(err)
	}
	callers := make(map[uint32][]xrefRow)
	for _, ref := range report.References {
		target := ref.Operand & 0xffffff
		switch ref.Mnemonic {
		case "JSR":
			target = ref.PC&0xff0000 | ref.Operand&0xffff
		case "JSL":
		default:
			continue
		}
		for _, owner := range ref.FunctionEntries {
			callers[target] = append(callers[target], xrefRow{ref.PC, owner, ref.LiveMX.M, ref.LiveMX.X, ref.InHookedBody})
		}
	}
	for target, want := range map[uint32][]xrefRow{
		0x009000: {{0x008200, 0x008200, 1, 0, true}, {0x018000, 0x018000, 1, 1, false}},
		0x009100: {{0x008300, 0x008300, 1, 0, true}, {0x008400, 0x008400, 1, 1, false}},
		0x009200: {{0x008500, 0x008500, 0, 0, false}, {0x008500, 0x008500, 0, 1, false}},
		0x019100: {{0x018004, 0x018000, 1, 1, false}},
	} {
		if got := callers[target]; !slices.Equal(got, want) {
			t.Errorf("callers of $%06X = %+v, want %+v", target, got, want)
		}
	}
}
