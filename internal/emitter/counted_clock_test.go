package emitter

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
)

func TestCountedLoopBeforeClockedMarker(t *testing.T) {
	const guard = "if (sr_compact_counted_loop_0123456789abcdef01234567(cpu)) { goto L_8123_M0X0; }"
	const run = "sr_compact_run_block(cpu, sr_compact_sequence_0123456789abcdef01234567, 0x818100u);"
	const native = "cpu->X++;"
	key := decoder.DecodeKey{PC: 0x818100}
	for _, body := range []string{run, native} {
		lines := emitBlockStatements(key, []string{guard, body})
		after := ClockPositions(strings.Join(lines, "\n")+"\n", map[uint32]uint8{key.PC: 33})
		if !strings.HasPrefix(after, "    "+guard+"\n") || strings.Count(after, "_clocked(") != 1 ||
			!strings.Contains(after, "0x21818100u") || (body == native && !strings.Contains(after, "WatchdogCheck();\n    "+native)) {
			t.Errorf("clocked prefix must precede a single ordinary root marker:\n%s", after)
		}
	}
}
