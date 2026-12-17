package emitter

import (
	"strings"
	"testing"

	"github.com/DerrickGold/snesrecomp-go/internal/codegen"
	"github.com/DerrickGold/snesrecomp-go/internal/cpu65816"
	"github.com/DerrickGold/snesrecomp-go/internal/decoder"
	"github.com/DerrickGold/snesrecomp-go/internal/ir"
)

func TestOpenJumpUsesActualTargetAndLocalFastPath(t *testing.T) {
	for _, opcode := range []byte{0x6c, 0x7c} {
		ctx := codegen.NewContext()
		i := &cpu65816.Instruction{Address: 0x8000, Opcode: opcode, Mnemonic: "JMP", Operand: 0x9000,
			DispatchEntries: []uint32{0x9100, 0, 0x9100}, DispatchOpen: true}
		local := map[decoder.DecodeKey]struct{}{{PC: 0x9100, M: 1, X: 0}: {}}
		source := strings.Join(emitIndirectDispatch(ctx, i, local), "\n")
		for _, want := range []string{"cpu_read16_bank_wrap", "cpu_accept_indirect_return", "goto L_9100_M1X0", "cpu_dispatch_has_entry", "cpu_trace_trapped_dispatch", "cpu_dispatch_paired_tail_from"} {
			if !strings.Contains(source, want) {
				t.Fatalf("missing %q:\n%s", want, source)
			}
		}
		if strings.Count(source, "goto L_9100_M1X0") != 1 || len(ctx.Demands) != 4 || strings.Contains(source, "dispatch_oob") || strings.Contains(source, "_idx") {
			t.Fatalf("open prefix became a selector bound or lost exact demands:\n%s", source)
		}
		if opcode == 0x7c && !strings.Contains(source, "(uint16)(0x9000u + cpu->X)") {
			t.Fatal("odd and out-of-prefix byte indices must address the actual ROM word")
		}
		if opcode == 0x6c && !strings.Contains(source, "cpu_read16_bank_wrap(cpu, 0x00,") {
			t.Fatal("absolute-indirect pointer must be read from bank zero")
		}
		ctx.OutlineTailTransfers = true
		ctx.NativeHotPaths = true
		outlined := strings.Join(emitIndirectDispatch(ctx, i, nil), "\n")
		if !strings.Contains(outlined, "sr_indirect_tail_transfer(") ||
			strings.Contains(outlined, "cpu_dispatch_has_entry(") ||
			ctx.TailTransferSites != 2 {
			t.Fatalf("nonlocal indirect jump did not use the shared transfer:\n%s", outlined)
		}
	}
}

func TestOpenPrefixAndThreadedContinuation(t *testing.T) {
	g, lowered := stateFixture(0x8000, [][]ir.Op{{ir.IndirectGoto{Seg: ir.SegRef{Kind: ir.AbsoluteIndirectX}}}})
	i := lowered[g.Entry][0].decoded.Instruction
	i.Opcode, i.Mnemonic, i.DispatchOpen = 0x7c, "JMP", true
	i.DispatchEntries = []uint32{0x9100, 0, 0x9100}
	site := ir.HandlerKey{Address: i.Address}
	flow := lowerFlow(g.Order, g, lowered, nil)
	if exit := flow.Blocks[0].Exit; !exit.Opaque || exit.Indexed == nil || *exit.Indexed != site {
		t.Fatal("open prefix must remain opaque but eligible for a conditional link")
	}
	i.DispatchOpen = false
	if lowerFlow(g.Order, g, lowered, nil).Blocks[0].Exit.Indexed != nil {
		t.Fatal("closed dispatch must retain its own lowering")
	}
	i.DispatchOpen = true
	local := map[decoder.DecodeKey]struct{}{{PC: 0x9100}: {}}
	plan := &ir.ThreadedPlan{Guards: map[ir.HandlerKey][]ir.HandlerKey{
		site: {{Address: 0x9100}, {Address: 0x9200}},
	}}
	ctx := codegen.NewContext()
	ctx.OutlineTailTransfers, ctx.NativeHotPaths = true, true
	out := strings.Join(emitDispatchWithPlan(ctx, i, local, plan), "\n")
	if strings.Count(out, "cpu_read16_bank_wrap(") != 1 || strings.Count(out, "sr_try_threaded_jump(") != 1 ||
		strings.Count(out, "goto L_9100_M0X0") != 1 || len(ctx.Demands) != 4 {
		t.Fatalf("duplicated a read or local edge or changed root demands:\n%s", out)
	}
	for _, step := range []string{"cpu_accept_indirect_return", "goto L_9100_M0X0",
		"_trap_target == 0x009200u && sr_try_threaded_jump", "goto L_9200_M0X0",
		"cpu_dispatch_has_entry", "cpu_trace_trapped_dispatch"} {
		_, rest, ok := strings.Cut(out, step)
		if !ok {
			t.Fatalf("missing or out-of-order %q in:\n%s", step, out)
		}
		out = rest
	}
}
