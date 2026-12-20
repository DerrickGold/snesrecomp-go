package emitter

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/config"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir/regions"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestIPLStreamPollEmission(t *testing.T) {
	// The graph has already proved the transaction after success. Exercise
	// the final retry edge independently of the stream discovery pass.
	const ordinary = "cpu_offer_apu_upload(cpu, 0x008000u, 0x2140u); "
	const stream = "cpu_offer_ipl_stream(cpu, 0x008000u, 0x2140u, 0x34u, 0x9123u); "
	image := make(rom.Image, 0x8000)
	copy(image, []byte{0xcd, 0x40, 0x21, 0xd0, 0xfb, 0x60})
	for _, mode := range []string{"ordinary", "native", "packed"} {
		t.Run(mode, func(t *testing.T) {
			ctx := codegen.NewContext()
			if mode == "packed" {
				ctx.Compact = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{})
				ctx.Compact.PackedFlow = true
			} else if mode == "native" {
				ctx.Compact = codegen.NewCompactCatalog()
			}
			if ctx.Compact != nil {
				ctx.TuneCompactIR, ctx.ComposeCompactIR = true, true
				ctx.Compact.Semantic.Fusion, ctx.Compact.Semantic.Entries = true, true
			}
			opt := FunctionOptions{Name: "Upload", Codegen: ctx, StripEntryNames: true, OutlineFunctionEntry: true}
			key := decoder.DecodeKey{PC: 0x8000, M: 1}
			plan := regions.IPLStream{PollPC: key.PC, Address: 0x2140, PointerDP: 0x34, ReturnWord: 0x9123}
			emit := func() string {
				t.Helper()
				r, err := EmitFunction(image, 0, 0x8000, 1, 0, opt)
				if err != nil {
					t.Fatal(err)
				}
				return r.Source
			}
			before := emit()
			opt.IPLStreams = map[decoder.DecodeKey]regions.IPLStream{key: plan}
			after := emit()
			if strings.Count(before, ordinary) != 1 || after != strings.Replace(before, ordinary, stream, 1) ||
				!strings.Contains(after, "if (cpu->_flag_Z == 0) { "+stream+"goto L_8000_M1X0;") {
				t.Fatalf("expected a single replacement on the taken edge\n%s\n%s", before, after)
			}
			if mode == "packed" && !strings.Contains(after, "sr_compact_run_block(") {
				t.Fatal("compare escaped packed execution")
			}
			if ctx.Compact != nil && ctx.Compact.SemanticCounts()["IPL_STREAMS"] != 1 {
				t.Fatal("missing final poll site")
			}
		})
	}
}

func TestIPLStreamPollRefusals(t *testing.T) {
	for _, tc := range []string{"different PC", "different port", "other width", "saved status", "conditional hook", "other branch", "wide read", "forward branch", "other compare"} {
		t.Run(tc, func(t *testing.T) {
			image := make(rom.Image, 0x8000)
			copy(image, []byte{0xcd, 0x40, 0x21, 0xd0, 0xfb, 0x60})
			key := decoder.DecodeKey{PC: 0x8000, M: 1}
			plan := regions.IPLStream{PollPC: key.PC, Address: 0x2140, PointerDP: 0x34, ReturnWord: 0x9123}
			ctx := codegen.NewContext()
			ctx.Compact = codegen.NewCompactCatalog()
			opt := FunctionOptions{Name: "Upload", Codegen: ctx}
			m, wantOffer := uint8(1), true
			switch tc {
			case "different PC":
				plan.PollPC++
			case "different port":
				image[1]++
			case "other width":
				key.X = 1
			case "saved status":
				key.PDepth, key.PStack = 1, 1
			case "conditional hook":
				opt.HLEFunctionIf = config.HLEFunctionIf{Function: "UploadFast", Predicate: "Ready"}
			case "other branch":
				image[3], wantOffer = 0xf0, false
			case "wide read":
				m, key.M, wantOffer = 0, 0, false
			case "forward branch":
				image[4], wantOffer = 0, false
			case "other compare":
				image[0], wantOffer = 0xec, false
			}
			opt.IPLStreams = map[decoder.DecodeKey]regions.IPLStream{key: plan}
			r, err := EmitFunction(image, 0, 0x8000, m, 0, opt)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(r.Source, "cpu_offer_ipl_stream(") || ctx.Compact.SemanticCounts()["IPL_STREAMS"] != 0 ||
				strings.Contains(r.Source, "cpu_offer_apu_upload(") != wantOffer {
				t.Fatal(r.Source)
			}
		})
	}
}

func TestMemoryPollWaitEmission(t *testing.T) {
	for _, tc := range []struct {
		name       string
		bytes      []byte
		address    string
		indexWidth bool
	}{
		{"absolute A", []byte{0xad, 0x34, 0x12, 0xd0, 0xfb, 0x6b}, "(((uint32)cpu->DB << 16) | 0x1234u)", false},
		{"direct A", []byte{0xa5, 0x34, 0xf0, 0xfc, 0x6b}, "(uint32)(uint16)(cpu->D + 0x34u)", false},
		{"long A", []byte{0xaf, 0x34, 0x12, 0x7f, 0x30, 0xfa, 0x6b}, "0x7f1234u", false},
		{"absolute X", []byte{0xae, 0x34, 0x12, 0x10, 0xfb, 0x6b}, "(((uint32)cpu->DB << 16) | 0x1234u)", true},
		{"absolute Y", []byte{0xac, 0x34, 0x12, 0xd0, 0xfb, 0x6b}, "(((uint32)cpu->DB << 16) | 0x1234u)", true},
	} {
		for m := uint8(0); m < 2; m++ {
			for x := uint8(0); x < 2; x++ {
				image := make(rom.Image, 0x8000)
				copy(image, tc.bytes)
				r, err := EmitFunction(image, 0, 0x8000, m, x, FunctionOptions{Name: "Poll"})
				if err != nil {
					t.Fatal(err)
				}
				width := "2"
				if (!tc.indexWidth && m == 1) || (tc.indexWidth && x == 1) {
					width = "1"
				}
				want := "cpu_poll_wait(cpu, 0x008000u, " + tc.address + ", " + width + "u); goto L_8000_"
				if !strings.Contains(r.Source, want) || strings.Count(r.Source, "cpu_poll_wait(") != 1 {
					t.Fatalf("%s M%dX%d: missing %s\n%s", tc.name, m, x, want, r.Source)
				}
				line := ""
				for _, v := range strings.Split(r.Source, "\n") {
					if strings.Contains(v, "cpu_poll_wait(") {
						line = v
					}
				}
				if !strings.Contains(line, "if (cpu->_flag_") {
					t.Fatal("poll callback escaped taken-edge guard")
				}
			}
		}
	}
}

func TestMemoryPollWaitRefusals(t *testing.T) {
	for name, code := range map[string][]byte{
		"immediate":                   {0xa9, 1, 0xd0, 0xfc, 0x6b},
		"indexed":                     {0xbd, 0x34, 0x12, 0xd0, 0xfb, 0x6b},
		"indirect":                    {0xb2, 0x34, 0xd0, 0xfc, 0x6b},
		"read modify write":           {0xce, 0x34, 0x12, 0xd0, 0xfb, 0x6b},
		"BIT depends on A":            {0x2c, 0x34, 0x12, 0xd0, 0xfb, 0x6b},
		"changes index":               {0xad, 0x34, 0x12, 0xe8, 0xd0, 0xfa, 0x6b},
		"masked loop not modeled yet": {0xad, 0x34, 0x12, 0x29, 1, 0xd0, 0xf9, 0x6b},
		"carry unrelated to load":     {0xad, 0x34, 0x12, 0xb0, 0xfb, 0x6b},
		"forward edge":                {0xad, 0x34, 0x12, 0xd0, 0, 0x6b},
	} {
		t.Run(name, func(t *testing.T) {
			image := make(rom.Image, 0x8000)
			copy(image, code)
			r, err := EmitFunction(image, 0, 0x8000, 1, 1, FunctionOptions{Name: "NotPoll"})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(r.Source, "cpu_poll_wait(") {
				t.Fatal("non-poll loop scheduled")
			}
		})
	}
}

func waitCodegen(mode string) *codegen.Context {
	c := codegen.NewContext()
	switch mode {
	case "packed":
		c.Compact = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{})
		c.Compact.PackedFlow = true
	case "native":
		c.Compact = codegen.NewCompactCatalog()
	}
	if c.Compact != nil {
		c.TuneCompactIR, c.ComposeCompactIR = true, true
		c.Compact.Semantic.Fusion, c.Compact.Semantic.Proofs = true, true
	}
	return c
}

func TestApuPortZeroPollEmission(t *testing.T) {
	for _, tc := range []struct {
		name                string
		m                   uint8
		opcode, low, branch byte
		want                bool
	}{
		{"byte LDA/BNE", 1, 0xad, 0x40, 0xd0, true},
		{"word LDA/BNE", 0, 0xad, 0x40, 0xd0, false},
		{"byte LDA/BEQ", 1, 0xad, 0x40, 0xf0, false},
		{"byte LDX/BNE", 1, 0xae, 0x40, 0xd0, false},
		{"read outside ports", 1, 0xad, 0x44, 0xd0, false},
	} {
		for _, mode := range []string{"ordinary", "native", "packed"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				image := make(rom.Image, 0x8000)
				copy(image, []byte{tc.opcode, tc.low, 0x21, tc.branch, 0xfb, 0x6b})
				r, err := EmitFunction(image, 0, 0x8000, tc.m, 1, FunctionOptions{Name: "Poll", Codegen: waitCodegen(mode)})
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(r.Source, "cpu_poll_apu_port_zero(") != tc.want {
					t.Fatal(r.Source)
				}
				if tc.want && !strings.Contains(r.Source, "if (cpu->_flag_Z == 0 && !cpu_poll_apu_port_zero(cpu, 0x008000u, 0x2140u)) { cpu_poll_wait(") {
					t.Fatal("APU poll lost its native backedge or the WRAM fallback")
				}
			})
		}
	}
}

func TestApuPortComparePollEmission(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		x, port, branch, rel byte
		want                 string
	}{
		{"byte token", 1, 0x40, 0xd0, 0xfb, "cpu_poll_apu_port_x(cpu, 0x008000u, 0x2140u, 1u)"},
		{"word token", 0, 0x42, 0xd0, 0xfb, "cpu_poll_apu_port_x(cpu, 0x008000u, 0x2142u, 2u)"},
		{"word crossing port range", 0, 0x43, 0xd0, 0xfb, ""},
		{"wait while equal", 1, 0x40, 0xf0, 0xfb, ""},
		{"forward branch", 1, 0x40, 0xd0, 0x00, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			image := make(rom.Image, 0x8000)
			copy(image, []byte{0xec, tc.port, 0x21, tc.branch, tc.rel, 0x6b})
			r, err := EmitFunction(image, 0, 0x8000, 1, tc.x, FunctionOptions{Name: "Poll"})
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if strings.Contains(r.Source, "cpu_poll_apu_port_x(") {
					t.Fatal(r.Source)
				}
			} else if !strings.Contains(r.Source, " && !"+tc.want) {
				t.Fatal(r.Source)
			}
		})
	}
}

// Verify the generic scheduler gets exactly one offer and only after the
// last comparison. The backedge reloads memory even if the adapter declines.
func TestCompareWaitEdges(t *testing.T) {
	for _, tc := range []struct {
		name string
		code []byte
		m    uint8
		want string
	}{
		{"absolute", []byte{0xad, 0x01, 0x01, 0xc9, 0x0a, 0xd0, 0xf9, 0x60}, 1, "0x0101u)"},
		{"wide", []byte{0xa5, 0x39, 0xc9, 0x42, 0x01, 0xd0, 0xf9, 0x60}, 0, "0x39u)"},
		{"two exits", []byte{0xa5, 0x30, 0xf0, 4, 0xc9, 0x12, 0xd0, 0xf8, 0x60}, 1, "0x30u)"},
		{"distinct exits", []byte{0xa5, 0x30, 0xf0, 5, 0xc9, 0x12, 0xd0, 0xf8, 0xea, 0x60}, 1, ""},
		{"extra incoming edge", []byte{0xb0, 4, 0xa5, 0x30, 0xf0, 4, 0xc9, 0x12, 0xd0, 0xf8, 0x60}, 1, ""},
		{"compare memory", []byte{0xa5, 0x30, 0xc5, 0x12, 0xd0, 0xfa, 0x60}, 1, ""},
		{"wrong register", []byte{0xa6, 0x30, 0xc9, 0x12, 0xd0, 0xfa, 0x60}, 1, ""},
		{"body side effect", []byte{0xa5, 0x30, 0xe8, 0xc9, 0x12, 0xd0, 0xf9, 0x60}, 1, ""},
	} {
		for _, mode := range []string{"plain", "compact", "packed"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				image := make(rom.Image, 0x8000)
				copy(image, tc.code)
				ctx := codegen.NewContext()
				if mode == "packed" {
					ctx.Compact = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{})
					ctx.Compact.PackedFlow = true
				} else if mode == "compact" {
					ctx.Compact = codegen.NewCompactCatalog()
				}
				r, err := EmitFunction(image, 0, 0x8000, tc.m, 0, FunctionOptions{Name: "CompareWait", Codegen: ctx})
				if err != nil {
					t.Fatal(err)
				}
				count := strings.Count(r.Source, "cpu_poll_wait(")
				if tc.want == "" {
					if count != 0 {
						t.Fatal(r.Source)
					}
					return
				}
				width := "1"
				if tc.m == 0 {
					width = "2"
				}
				if count != 1 || !strings.Contains(r.Source, "if (cpu->_flag_Z == 0) { cpu_poll_wait(cpu, 0x008000u, ") || !strings.Contains(r.Source, tc.want) || !strings.Contains(r.Source, ", "+width+"u); goto L_8000_") {
					t.Fatal(r.Source)
				}
			})
		}
	}
}
