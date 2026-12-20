package emitter

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/config"
	"github.com/DerrickGold/snesrecomp-go/internal/rom"
)

func TestUnmappedWrappedOperandTrap(t *testing.T) {
	image := make(rom.Image, 0x10000)
	image[0x7ffe], image[0x7fff] = 0xea, 0xef // NOP, SBC long with unmapped operand
	for _, pc := range []uint16{0xfffe, 0xffff} {
		if _, err := EmitFunction(image, 0, pc, 1, 1, FunctionOptions{}); err == nil {
			t.Fatalf("accepted unmapped operand in strict mode at %04x", pc)
		}
		r, err := EmitFunction(image, 0, pc, 1, 1, FunctionOptions{UnresolvedAllowed: true})
		if err != nil {
			t.Fatal(err)
		}
		guard := "cpu_trace_unresolved_stub_trap"
		if pc == 0xfffe {
			guard = "cpu_trace_unresolved_goto_trap"
		}
		if !strings.Contains(r.Source, guard) || !strings.Contains(r.Source, "0x00FFFF") || strings.Contains(r.Source, "SBC") || strings.Contains(r.Source, "cpu_sbc") {
			t.Fatalf("lost guard or executed a partial operation:\n%s", r.Source)
		}
	}
}

func TestTakenBranchToUnmappedWrappedOperand(t *testing.T) {
	image := make(rom.Image, 0x10000)
	copy(image[0x7ffc:], []byte{0xd0, 1, 0x60, 0xef}) // BNE to unmapped SBC, else RTS
	r, err := EmitFunction(image, 0, 0xfffc, 1, 1, FunctionOptions{UnresolvedAllowed: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(r.Source, "RecompStackPop(); return cpu_trace_unresolved_goto_trap(") != 1 || strings.Contains(r.Source, "cpu_sbc") {
		t.Fatalf("conditional trap did not leave its activation once:\n%s", r.Source)
	}
}

func TestUnmappedWrappedOperandConditionalReplacement(t *testing.T) {
	image := make(rom.Image, 0x8000)
	image[0x7fff] = 0xef
	r, err := EmitFunction(image, 0, 0xffff, 1, 1, FunctionOptions{
		UnresolvedAllowed: true,
		HLEFunctionIf:     config.HLEFunctionIf{Function: "Body", Predicate: "Ready", SourceAware: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	gate := strings.Index(r.Source, "if (Ready(")
	body := strings.Index(r.Source, "_r = Body(")
	trap := strings.Index(r.Source, "return cpu_trace_unresolved_stub_trap(")
	if gate < 0 || body <= gate || trap <= body || strings.Count(r.Source, "RecompStackPop();") != 2 {
		t.Fatalf("conditional replacement or fallback was lost:\n%s", r.Source)
	}
}
