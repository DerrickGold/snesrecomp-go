package upd77c25

import (
	_ "embed"
	"fmt"
	"strings"
)

// One implementation per host boundary, including reset and the two streams.
// The wait addresses and the internal RAM layout are revision-specific.
const dsp1WaitCount = 85

//go:embed dsp1/ports.c.inc
var dsp1Ports string

//go:embed dsp1/arithmetic.c.inc
var dsp1Arithmetic string

//go:embed dsp1/geometry.c.inc
var dsp1Geometry string

//go:embed dsp1/commands.c.inc
var dsp1Commands string

func verifiedCommands(p *Program, image []byte, a *analysis, s Summary) bool {
	if s.ImageSHA256 != verifiedDSP1SHA256 || s.Waits != dsp1WaitCount || a.undefinedJumps != 0 {
		return false
	}
	// The input buffer and the decoded words are independent API arguments.
	known, err := Decode(image, false)
	if err != nil || *known != *p {
		return false
	}
	_, ok := proveNativePhase(p, a, 0x3ac, 0x414)
	return ok
}

func emitCommands(b *strings.Builder) {
	b.WriteString(projection06)
	fmt.Fprintf(b, "\n#define SNESRECOMP_DSP1_COMMAND_HLE %d\n\n", dsp1WaitCount)
	for _, source := range []string{dsp1Ports, dsp1Arithmetic, dsp1Geometry, dsp1Commands} {
		b.WriteString(source)
		b.WriteByte('\n')
	}
}
