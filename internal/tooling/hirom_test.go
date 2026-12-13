package tooling

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func analysisHiROM() rom.Image {
	image := make(rom.Image, 0x20000)
	copy(image[0xffc0:], "SYNTHETIC HIROM TEST ")
	image[0xffd5], image[0xffd7] = 0x21, 7
	image[0xffdc], image[0xffdd] = 0xff, 0xff
	image[0xfffd] = 0x80
	return image
}

func TestHiROMRTSWebUsesProgramBankAndFullWindow(t *testing.T) {
	image := analysisHiROM()
	copy(image[0x100:], []byte{0x48, 0x60})             // PHA; RTS at $C0:0101
	copy(image[0x110:], []byte{0xa9, 0xff, 0x02, 0x48}) // push continuation $0300
	copy(image[0x120:], []byte{0x20, 0x00, 0x02})       // JSR to a stack-peeking helper
	copy(image[0x200:], []byte{0xa3, 1, 0x1a, 0x9d, 0x12, 0, 0x60})
	copy(image[0x300:], []byte{0xea, 0xea, 0x60})
	image[0xffff], image[0x10000] = 0x48, 0x60 // adjacent file bytes in different program banks
	copy(image[0x18100:], []byte{0x48, 0x60})
	dir := t.TempDir()
	path := filepath.Join(dir, "fixture.smc")
	if err := os.WriteFile(path, append(make([]byte, 512), image...), 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "bankc0.cfg"), "bank = C0\n")
	var output bytes.Buffer
	opts := RTSCensusOptions{ROMPath: path, CFGDir: dir, YieldHelpers: true, Output: &output}
	report, err := CensusRTSWebs(opts)
	if err != nil {
		t.Fatal(err)
	}
	if report.UncoveredSites != 2 || report.UncoveredPushes != 1 || report.YieldHelpers != 1 {
		t.Fatalf("report %+v\n%s", report, output.String())
	}
	for _, want := range []string{"PHA;RTS dispatch @c0:0101", "push @c0:0110", "cont $0300", "continuation C0:0123", "PHA;RTS dispatch @c1:8101"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("missing %q in:\n%s", want, output.String())
		}
	}
	for _, tc := range []struct {
		bank byte
		want string
	}{{0x40, "@40:0101"}, {0x00, ""}, {0x01, "@01:8101"}} {
		output.Reset()
		opts.Bank = &tc.bank
		report, err := CensusRTSWebs(opts)
		if err != nil {
			t.Fatal(err)
		}
		wantSites := 1
		if tc.want == "" {
			wantSites = 0
		}
		if report.UncoveredSites != wantSites || !strings.Contains(output.String(), tc.want) {
			t.Errorf("bank %02x: %+v\n%s", tc.bank, report, output.String())
		}
	}
}

func TestHiROMRawWordReferences(t *testing.T) {
	image := analysisHiROM()
	for _, off := range []int{0x0100, 0x9000, 0x10100} {
		copy(image[off:], []byte{0x34, 0x92})
	}
	for _, tc := range []struct {
		query XrefQuery
		want  []uint32
	}{
		{XrefQuery{Address: 0x9234, Bits: 16}, []uint32{0xc00100, 0xc09000, 0xc10100}},
		{XrefQuery{Address: 0x409234, Bits: 24}, []uint32{0x400100, 0x409000}},
		{XrefQuery{Address: 0x009234, Bits: 24}, []uint32{0x009000}},
		{XrefQuery{Address: 0x7e9234, Bits: 24}, nil},
	} {
		words := collectXrefRawWords(image, tc.query, nil, nil, true, false)
		if len(words) != len(tc.want) {
			t.Fatalf("query %+v: %+v, want %x", tc.query, words, tc.want)
		}
		for i, w := range words {
			if w.PC != tc.want[i] {
				t.Errorf("query %+v: got %06x, want %06x", tc.query, w.PC, tc.want[i])
			}
		}
	}
}

func TestHiROMIndirectTableUsesEffectiveBank(t *testing.T) {
	image := analysisHiROM()
	jump := &cpu65816.Instruction{Mnemonic: "JMP", Mode: cpu65816.INDIR, Operand: 0x0100}
	if hasROMTableOperand(image, 0xc0, jump) {
		t.Fatal("JMP ($0100) reads bank-zero RAM")
	}
	jump.Mode = cpu65816.INDIRX
	if !hasROMTableOperand(image, 0xc0, jump) || hasROMTableOperand(image, 0, jump) {
		t.Fatal("JMP ($0100,X) must use the program bank")
	}
}

func TestHiROMTableFirstPreservesLowTargetsAndSources(t *testing.T) {
	dir := t.TempDir()
	image := analysisHiROM()
	copy(image[0x200:], []byte{0x80, 0x2e})                // BRA $0230
	copy(image[0x202:], []byte{0xa9, 1, 0x85, 0x10, 0x60}) // unconfigured routine
	image[0x230], image[0x240] = 0x60, 0x60
	copy(image[0x300:], []byte{0, 2, 2, 2, 0x40, 2}) // two known targets around the missing one
	path := filepath.Join(dir, "fixture.sfc")
	if err := os.WriteFile(path, image, 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "bankc0.cfg"), "bank = C0\nfunc First 0200 entry_mx:1,1\nfunc Anchor 0240 entry_mx:1,1\n")
	report, err := AnalyzeAuthoredShadow(ShadowAnalysisOptions{ROMPath: path, CFGDir: dir, Jobs: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.TableFirstTargets) != 1 {
		t.Fatalf("targets=%+v rejections=%+v", report.TableFirstTargets, report.TableFirstRejections)
	}
	target := report.TableFirstTargets[0]
	if target.TargetPC != 0xc00202 || len(target.Sources) != 1 || target.Sources[0].WordPC != 0xc00302 {
		t.Fatalf("target=%+v", target)
	}
}
