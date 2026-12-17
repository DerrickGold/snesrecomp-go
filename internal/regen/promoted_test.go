package regen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/optimization"
)

// promotedFixture generates a small LoROM program whose reset vector is
// $00:8000, and returns the report of -fpromote-state and the output folder.
func promotedFixture(t *testing.T, code map[uint32][]byte, cfg string, passes ...string) (map[string]string, string) {
	t.Helper()
	return hostedFixture(t, code, cfg, nil, passes...)
}

// hostedFixture does the same for a port with C files of its own.
func hostedFixture(t *testing.T, code map[uint32][]byte, cfg string, hosts []string, passes ...string) (map[string]string, string) {
	t.Helper()
	options := promotedOptions(t, code, cfg)
	options.CompactCode, options.HostSources = true, hosts
	options.Optimization = optimization.Request{Profile: "shipping", Overrides: append([]string{"promote-state"}, passes...)}
	return promotedRun(t, options), options.OutputDir
}

// promotedOptions writes the program and its configuration, for compact or
// ordinary output.
func promotedOptions(t *testing.T, code map[uint32][]byte, cfg string) Options {
	t.Helper()
	root := t.TempDir()
	image := bytes.Repeat([]byte{0x60}, 0x8000) // a wrong decode runs into an RTS
	// Native NMI and reset. The NMI handler returns at once.
	copy(image[0x7fea:], []byte{0xf0, 0xff})
	copy(image[0x7ffc:], []byte{0x00, 0x80})
	image[0x7ff0] = 0x40 // RTI
	for pc, routine := range code {
		copy(image[pc&0x7fff:], routine)
	}
	dir := filepath.Join(root, "cfg")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"fixture.sfc": string(image), "cfg/bank00.cfg": "bank = 00\n" + cfg} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return Options{ROMPath: filepath.Join(root, "fixture.sfc"), ConfigDir: dir, OutputDir: filepath.Join(root, "out"), Jobs: 2, AllowStubs: true,
		PromotedReport: filepath.Join(root, "report.json")}
}

// promotedRun generates and gives the reason for every routine that has no
// promoted body, by its address and widths.
func promotedRun(t *testing.T, options Options) map[string]string {
	t.Helper()
	if _, err := Run(options); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(options.PromotedReport)
	if err != nil {
		t.Fatal(err)
	}
	var entries []struct {
		PC, M, X uint32
		Piece    int
		Reason   string
	}
	if err := json.Unmarshal(data, &entries); err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, e := range entries {
		if e.Piece == 0 {
			found[fmt.Sprintf("%06X M%dX%d", e.PC, e.M, e.X)] = e.Reason
		}
	}
	return found
}

func generated(t *testing.T, dir string) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.c"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no generated C: %v", err)
	}
	var all strings.Builder
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(data)
	}
	return all.String()
}

// The code at $8100 is entered by a jump, over an address that the program
// pushed itself. Its RTS goes there, at the widths it returns with. The end
// returns through two such addresses in a row, as some games do to start up.
func TestTraceFollowsPushedReturnAddresses(t *testing.T) {
	found, _ := promotedFixture(t, map[uint32][]byte{
		// CLC, XCE, REP #$30, JSL $00:8080, SEP #$30, JSL $00:8080, JMP $80A0
		0x8000: {0x18, 0xfb, 0xc2, 0x30, 0x22, 0x80, 0x80, 0x00, 0xe2, 0x30, 0x22, 0x80, 0x80, 0x00, 0x4c, 0xa0, 0x80},
		0x8080: {0xf4, 0x8f, 0x80, 0x4c, 0x00, 0x81}, // PEA $808F, JMP $8100
		0x8090: {0x6b},                               // RTL, to the JSL
		0x8100: {0xe6, 0x10, 0x60},                   // INC $10, RTS
		// LDX #$FF, TXS, PEA $80AF, PEA $80BF, RTS
		0x80a0: {0xa2, 0xff, 0x9a, 0xf4, 0xaf, 0x80, 0xf4, 0xbf, 0x80, 0x60},
		0x80b0: {0x80, 0xfe},       // BRA *
		0x80c0: {0xe6, 0x12, 0x60}, // INC $12, RTS
	}, "func Reset 8000 entry_mx:1,1\nfunc FarReturn 8090 entry_mx:0,0\nfunc FarReturn 8090 entry_mx:0,1\n"+
		"func FarReturn 8090 entry_mx:1,0\nfunc FarReturn 8090 entry_mx:1,1\n"+
		"func Main 80B0 entry_mx:1,1\nfunc Main 80B0 entry_mx:0,1\nfunc Clear 80C0 entry_mx:1,1\n")
	for _, want := range []string{"008090 M0X0", "008090 M1X1", "0080C0 M1X1", "0080B0 M1X1"} {
		if reason, ok := found[want]; !ok || reason == "unreached" {
			t.Errorf("$%s: found %v, %q, though a return goes there", want, ok, reason)
		}
	}
	for _, unwanted := range []string{"008090 M0X1", "008090 M1X0", "0080B0 M0X1"} {
		if reason := found[unwanted]; reason != "unreached" {
			t.Errorf("$%s: %q, but nothing gets there at those widths", unwanted, reason)
		}
	}
}

// A program that runs from the fast mirror has $80 in PB. A body that pushes
// its bank has to push that, and calls to it stay direct.
func TestPromotedCodeKeepsTheBankMirror(t *testing.T) {
	code := func(bank byte) map[uint32][]byte {
		return map[uint32][]byte{
			0x8000: {0x18, 0xfb, 0x5c, 0x10, 0x80, bank},                         // CLC, XCE, JML bank:8010
			0x8010: {0xe2, 0x30, 0x22, 0x40, 0x80, bank, 0x22, 0x40, 0x80, bank}, // SEP #$30, two JSL bank:8040
			0x801a: {0x80, 0xfe},                                                 // BRA *
			0x8040: {0x8b, 0x4b, 0xab, 0xad, 0x00, 0x90, 0x85, 0x12, 0xab, 0x6b}, // PHB, PHK, PLB, LDA $9000, STA $12, PLB, RTL
		}
	}
	for bank, want := range map[byte]string{0x00: "0x00u", 0x80: "0x80u"} {
		_, out := promotedFixture(t, code(bank), "func Reset 8000 entry_mx:1,1\n")
		text := generated(t, out)
		i := strings.Index(text, "int sr_promoted_008040_m1x1(CpuState *cpu, uint8 *sp) {")
		if i < 0 {
			t.Fatalf("no fast body for $00:8040 with bank %02X", bank)
		}
		body := text[i : i+strings.Index(text[i:], "\n}\n")]
		if !strings.Contains(body, "sp[-1] = (uint8)("+want+");") {
			t.Errorf("with bank %02X the body does not push %s:\n%s", bank, want, body)
		}
		if calls := strings.Count(text, "sr_promoted_008040_m1x1(cpu, sp - 3)"); calls != 2 {
			t.Errorf("with bank %02X there are %d direct calls, want 2", bank, calls)
		}
	}
}

// Both widths of $8100 are decoded, because the table jump could find either.
// Only one is entered. The other goes, and what names it reports it.
func TestDropUnreachedLeavesOutWidths(t *testing.T) {
	code := map[uint32][]byte{
		0x8000: {0x18, 0xfb, 0xe2, 0x30, 0x20, 0x00, 0x81, 0x80, 0xfe}, // CLC, XCE, SEP #$30, JSR $8100, BRA *
		0x8100: {0xa5, 0x10, 0x69, 0x01, 0x85, 0x10, 0x60},             // LDA $10, ADC #$01, STA $10, RTS
	}
	cfg := "func Reset 8000 entry_mx:1,1\nfunc Count 8100 entry_mx:1,1\nfunc Count 8100 entry_mx:1,0\n"
	for _, drop := range []bool{false, true} {
		var passes []string
		if drop {
			passes = append(passes, "drop-unreached")
		}
		found, out := promotedFixture(t, code, cfg, passes...)
		if found["008100 M1X0"] != "unreached" || found["008100 M1X1"] != "" {
			t.Fatalf("unexpected trace: %v", found)
		}
		text := generated(t, out)
		if !strings.Contains(text, "RecompReturn Count_M1X1(CpuState *cpu) {") {
			t.Errorf("drop %v: the variant in use is missing", drop)
		}
		if body := strings.Contains(text, "RecompReturn Count_M1X0(CpuState *cpu) {\n"); body == drop {
			t.Errorf("drop %v: the variant nothing enters has a body: %v", drop, body)
		}
	}
}

// The port's C calls a variant by name. It stays, and so does what it needs.
func TestDropUnreachedKeepsWhatThePortCalls(t *testing.T) {
	code := map[uint32][]byte{
		0x8000: {0x18, 0xfb, 0xe2, 0x30, 0x20, 0x00, 0x81, 0x80, 0xfe}, // CLC, XCE, SEP #$30, JSR $8100, BRA *
		0x8100: {0x20, 0x40, 0x81, 0x60},                               // JSR $8140, RTS
		0x8140: {0xe6, 0x10, 0x60},                                     // INC $10, RTS
	}
	host := filepath.Join(t.TempDir(), "port.c")
	if err := os.WriteFile(host, []byte("void hook(CpuState *cpu) { Count_M1X0(cpu); }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := "func Reset 8000 entry_mx:1,1\nfunc Count 8100 entry_mx:1,1\nfunc Count 8100 entry_mx:1,0\nfunc Count 8100 entry_mx:0,1\n"
	found, out := hostedFixture(t, code, cfg, []string{host}, "drop-unreached")
	text := generated(t, out)
	for _, name := range []string{"Count_M1X1", "Count_M1X0", "bank_00_8140_M1X1", "bank_00_8140_M1X0"} {
		if !strings.Contains(text, "RecompReturn "+name+"(CpuState *cpu) {\n") {
			t.Errorf("%s has no body: %v", name, found)
		}
	}
	for _, name := range []string{"Count_M0X1", "bank_00_8140_M0X1"} {
		if strings.Contains(text, "RecompReturn "+name+"(CpuState *cpu) {\n") {
			t.Errorf("%s has a body, but nothing calls it: %v", name, found)
		}
	}
}

// Ordinary output gets the same bodies, with names in their entries and
// without any of the compact helpers. Without the pass they go away again.
func TestPromotedCodeInOrdinaryOutput(t *testing.T) {
	options := promotedOptions(t, map[uint32][]byte{
		// CLC, XCE, REP #$30, LDX #$0002, JSR $8080, JSR ($8040,X), BRA *
		0x8000: {0x18, 0xfb, 0xc2, 0x30, 0xa2, 0x02, 0x00, 0x20, 0x80, 0x80, 0xfc, 0x40, 0x80, 0x80, 0xfe},
		0x8040: {0x80, 0x80, 0x90, 0x80},
		0x8080: {0xe6, 0x10, 0x60}, // INC $10, RTS
		0x8090: {0xe6, 0x12, 0x60}, // INC $12, RTS
	}, "func Reset 8000 entry_mx:1,1\nfunc First 8080 entry_mx:0,0\nfunc Second 8090 entry_mx:0,0\n")
	options.Optimization = optimization.Request{Overrides: []string{"promote-state"}}
	found := promotedRun(t, options)
	for _, want := range []string{"008080 M0X0", "008090 M0X0"} {
		if reason, ok := found[want]; !ok || reason != "" {
			t.Errorf("$%s: found %v, %q, not promoted", want, ok, reason)
		}
	}
	if _, err := os.Stat(filepath.Join(options.OutputDir, "compact_v2.h")); err == nil {
		t.Error("ordinary output has compact helpers")
	}
	source := generated(t, options.OutputDir)
	for _, want := range []string{
		`#include "promoted_v2.h"`,
		`return SR_PROMOTED_ENTER(cpu, &sr_promoted_008080_m0x0_entry, First_M0X0_ordinary, "First_M0X0", 0x00008080u, 0u);`,
		"const SrPromotedTable sr_promoted_table = {",
	} {
		if !strings.Contains(source, want) {
			t.Errorf("no %s", want)
		}
	}
	options.Optimization, options.PromotedReport = optimization.Request{}, ""
	if _, err := Run(options); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(options.OutputDir, "promoted*")); len(left) != 0 {
		t.Errorf("left behind without the pass: %v", left)
	}
}

// TestPromotedCopyWorksInAnyBank runs a copy loop and a record in a data bank
// that the program loads from a variable. The copy can go anywhere, so its body
// may not insist on low work RAM. The fields of the record tell that it does.
func TestPromotedCopyWorksInAnyBank(t *testing.T) {
	code := map[uint32][]byte{
		// CLC, XCE, REP #$30, LDX #$1FFF, TXS, PHB, LDA $86, PHA, PLB, PLB, JSR $8040, JSR $8080, PLB, BRA back
		0x8000: {0x18, 0xfb, 0xc2, 0x30, 0xa2, 0xff, 0x1f, 0x9a, 0x8b, 0xa5, 0x86, 0x48, 0xab, 0xab, 0x20, 0x40, 0x80, 0x20, 0x80, 0x80, 0xab, 0x80, 0xf1},
		// LDY #$0000, LDX $24, LDA [$20],Y, STA $0000,X, INX, INX, INY, INY, CPY $2A, BNE back, RTS
		0x8040: {0xa0, 0, 0, 0xa6, 0x24, 0xb7, 0x20, 0x9d, 0, 0, 0xe8, 0xe8, 0xc8, 0xc8, 0xc4, 0x2a, 0xd0, 0xf3, 0x60},
		// LDX $24, LDA $0002,X, STA $0000,X, RTS
		0x8080: {0xa6, 0x24, 0xbd, 2, 0, 0x9d, 0, 0, 0x60},
	}
	options := promotedOptions(t, code, "func Reset 8000 entry_mx:1,1\nfunc Copy 8040 entry_mx:0,0\nfunc Record 8080 entry_mx:0,0\n")
	options.Optimization = optimization.Request{Overrides: []string{"promote-state"}}
	promotedRun(t, options)
	text := generated(t, options.OutputDir)
	for pc, needs := range map[string]bool{"008040": false, "008080": true} {
		m := regexp.MustCompile("sr_promoted_" + pc + `_m0x0_entry = \{\w+, 0x([0-9a-f]{2})`).FindStringSubmatch(text)
		if m == nil {
			t.Fatalf("$%s has no promoted body", pc)
		}
		flags, err := strconv.ParseUint(m[1], 16, 8)
		if err != nil || (flags&4 != 0) != needs {
			t.Errorf("$%s: flags %s, need a low bank %v", pc, m[1], needs)
		}
	}
}
