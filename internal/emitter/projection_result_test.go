package emitter

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func projectionResultSource(t *testing.T, data []byte, packed, prefix, projection bool) (string, string) {
	t.Helper()
	c := codegen.NewContext()
	c.Compact = codegen.NewCompactCatalog()
	if packed {
		c.Compact = codegen.NewProfiledCompactCatalog(map[uint32]struct{}{0x8100: {}})
	}
	c.TuneCompactIR = true
	c.ComposeCompactIR = true
	c.DSP1ProjectionIR = projection
	image := make(rom.Image, 0x8000)
	copy(image, data)
	fn, err := EmitFunction(image, 0, 0x8000, 0, 0, FunctionOptions{Name: "Result", Codegen: c, StripEntryNames: true, OutlineFunctionEntry: true, ThreadedPrefix: prefix})
	if err != nil {
		t.Fatal(err)
	}
	_, support := c.Compact.Sources(nil)
	return fn.Source, support
}

func TestProjectionResultOrder(t *testing.T) {
	// Two consumes with live carry on entry to ADC. Preserve the five
	// ordered stores and the final compare and conditional transfer.
	data := []byte{0x18, 0xa9, 0, 0xff, 0x65, 0x9a, 0x6d, 0, 0x60, 0x85, 0x1e, 0x95, 0x3a, 0x95, 0x34,
		0xad, 0, 0x60, 0xc9, 0, 3, 0x85, 0x18, 0x95, 0x0e, 0xb0, 1, 0x60, 0x60}
	const helper = "sr_compact_projection_result_"
	for _, packed := range []bool{false, true} {
		source, support := projectionResultSource(t, data, packed, true, true)
		start := strings.Index(support, "int "+helper)
		if start < 0 || !strings.Contains(source, helper) {
			t.Fatalf("packed=%v missing result helper: %.1100s", packed, source)
		}
		body := strings.SplitN(support[start:], "#else", 2)[0]
		for _, want := range []string{"!sr_unobserved_wram(0)", "real->DB & 0x60u", "real->D", "cpu->X", "cpu_trace_block(real", "real->A = cpu->A", "real->_flag_C = cpu->_flag_C", "sr_dsp1_project06_read(cpu, cpu->DB", "sr_write_wram16(real", "sr_write_wram16(real", "sr_write_wram16(real", "real->A = cpu->A", "sr_dsp1_project06_read(cpu, cpu->DB", "sr_write_wram16(real", "sr_write_wram16(real", "return 1;"} {
			next := strings.Index(body, want)
			if next < 0 {
				t.Fatalf("packed=%v missing %q in %.800s", packed, want, body)
			}
			body = body[next+len(want):]
		}
		if packed && !strings.Contains(source, "sr_compact_run_block(") {
			t.Fatal("lost packed fallback")
		}
	}
}

func TestProjectionResultBoundaries(t *testing.T) {
	first := []byte{0xa9, 0, 0, 0x6d, 0, 0x60, 0x49, 0xff, 0xff, 0x38, 0xe9, 0x7f, 0, 0x85, 0x1c, 0x95, 0x32, 0x80, 1, 0xea, 0x60}
	for _, tc := range []struct {
		name                     string
		data                     []byte
		prefix, projection, want bool
	}{
		{"two stores", first, true, true, true},
		{"long bank", []byte{0xaf, 0, 0x60, 0x80, 0x85, 0x1c, 0x95, 0x32, 0x80, 1, 0xea, 0x60}, true, true, true},
		{"ordinary", first, false, true, false},
		{"no device lowering", first, true, false, false},
		{"status", []byte{0xad, 0, 0x70, 0x85, 0x1c, 0x95, 0x32, 0x80, 1, 0xea, 0x60}, true, true, false},
		{"MMIO", []byte{0xad, 0, 0x60, 0x8d, 0, 0x21, 0x85, 0x1c, 0x95, 0x32, 0x80, 1, 0xea, 0x60}, true, true, false},
		{"index mutation", []byte{0xad, 0, 0x60, 0xe8, 0x85, 0x1c, 0x95, 0x32, 0x80, 1, 0xea, 0x60}, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, support := projectionResultSource(t, tc.data, false, tc.prefix, tc.projection)
			if strings.Contains(source+support, "sr_compact_projection_result_") != tc.want {
				t.Fatalf("expected selected=%v, got %.750s", tc.want, source)
			}
		})
	}
}
