package emitter

import (
	"github.com/DerrickGold/snesrecomp-go/internal/cfg"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
	"strings"
	"testing"
)

func TestClockWindowCheckpoints(t *testing.T) {
	const prefix = "switch (sr_compact_clock_window_0123456789abcdef01234567(cpu)) { case 1u: goto L_8000_M0X0; case 2u: goto L_8010_M0X0; }"
	const run = "sr_compact_run_block(cpu, sr_compact_sequence_0123456789abcdef01234567, 0x818000u);"
	const native = "cpu->X++;"
	key := decoder.DecodeKey{PC: 0x818000}
	for _, body := range []string{run, native} {
		statements := emitBlockStatements(key, []string{prefix, body})
		tagged := ClockPositions(strings.Join(statements, "\n")+"\n", map[uint32]uint8{key.PC: 37})
		if !strings.HasPrefix(tagged, "    "+prefix+"\n") || strings.Count(tagged, "_clocked(") != 1 ||
			!strings.Contains(tagged, "0x25818000u") || body == native && !strings.Contains(tagged, "WatchdogCheck();\n    "+body) {
			t.Fatal(tagged)
		}
	}
}

func TestClockWindowWidthAndEdgeCosts(t *testing.T) {
	const start = 0x808000
	block := &cfg.Block{Lead: start}
	pc := uint32(start)
	add := func(op, n, m uint8, operand uint32) {
		block.Instructions = append(block.Instructions, &decoder.DecodedInstruction{
			Key: decoder.DecodeKey{PC: pc, M: m}, Instruction: &cpu65816.Instruction{Opcode: op, Length: n, Operand: operand},
		})
		pc += uint32(n)
	}
	add(0xe2, 2, 0, 0x20) // SEP, then the narrow immediate
	add(0xa9, 2, 1, 0x88)
	add(0x85, 2, 1, 0x10)
	add(0xd0, 2, 1, 0xf8)
	node := ir.FlowBlock{PC: start, Instructions: make([][]ir.Op, 4), Exit: ir.FlowExit{Edges: []ir.FlowEdge{
		{Kind: ir.FlowNext, PC: pc, M: 1}, {Kind: ir.FlowTaken, PC: start, M: 1},
	}}}
	sum, ok := windowCost(block, node)
	if !ok || sum.End != pc || sum.Cost.Taken == 0 || sum.Cost.DirectPage == 0 {
		t.Fatalf("%+v ok=%v", sum, ok)
	}
	block.Instructions[1].Key.M = 0
	if _, ok := windowCost(block, node); ok {
		t.Fatal("accepted stale immediate width")
	}
	block.Instructions[1].Key.M = 1
	node.Exit.Edges[1].PC = start + 2
	if _, ok := windowCost(block, node); ok {
		t.Fatal("accepted overlapping transfer")
	}
	node.Exit.Edges[1].PC = start
	block.Lead--
	if _, ok := windowCost(block, node); ok {
		t.Fatal("accepted split block with a different checkpoint")
	}
}
